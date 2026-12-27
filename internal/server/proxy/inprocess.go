package proxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/uxrecord"
)

// The server's own requests that act for a user rather than for the platform
// (the Batch API, internal/server/batch) take the path a client's request
// takes, with no connection in between: the model is looked up, a request for
// a deployment put to sleep is held while it wakes, and the request is
// routed, retried across replicas, counted and recorded, so it is the
// deployment's traffic, unlike a probe (probe.go).

// MaxInProcessReply is the largest response Do keeps.
const MaxInProcessReply = 16 << 20

// inProcessReplyLimit is MaxInProcessReply; a test lowers it.
var inProcessReplyLimit = MaxInProcessReply

// InProcessReply is what an in-process request came to.
type InProcessReply struct {
	// Status is the response's status, 0 when none came.
	Status int
	// RequestID is the gateway's id of the request.
	RequestID string
	Body      []byte
	// RetryAfter is the delay the response asked for.
	RetryAfter time.Duration
	// TooLarge: the response was longer than MaxInProcessReply, so Body is cut.
	TooLarge bool
	// Err is the context's error when ctx ended before the response did.
	Err error
}

// Identify names the caller of a request from its API key, as the /v1 entry
// does: a key is required unless an administrator turned open access on.
// False when the key is missing or invalid.
func (p *Proxy) Identify(r *http.Request) (uxrecord.Caller, bool) {
	caller, _, ok := p.identifyKey(r)
	return caller, ok
}

// identifyKey is Identify that also returns the key's identity, whose scope
// limits the deployments the request may reach.
//
// A presented key is always verified, even when open access is on: open access
// answers "may a request arrive without a key", not "is every key accepted".
// A request without a key is refused unless an administrator explicitly opened
// the gateway, and an unreadable setting counts as closed.
func (p *Proxy) identifyKey(r *http.Request) (uxrecord.Caller, store.APIKeyIdentity, bool) {
	caller := uxrecord.Caller{Source: uxrecord.SourceAPI, ReceivedMS: time.Now().UnixMilli()}
	key := auth.BearerToken(r.Header.Get("Authorization"))
	if key == "" {
		if !p.inferenceOpenAccess() {
			return caller, store.APIKeyIdentity{}, false
		}
		return caller, store.APIKeyIdentity{}, true
	}
	identity, ok := p.store.ResolveAPIKey(key)
	if !ok {
		return caller, store.APIKeyIdentity{}, false
	}
	caller.TenantID, caller.APIKeyID, caller.UserID = identity.TenantID, identity.KeyID, identity.UserID
	return caller, identity, true
}

// DoOption adjusts an in-process request.
type DoOption func(*http.Request)

// WithDeploymentID fixes an internal request to one deployment. The request's
// model field remains a protocol field only; it cannot select a different
// deployment. The option is honored by Do and InternalTransport, both of
// which enter the same authenticated gateway path.
func WithDeploymentID(id uint) DoOption {
	return func(r *http.Request) {
		if id != 0 {
			r.Header.Set(internalDeploymentHeader, strconv.FormatUint(uint64(id), 10))
		}
	}
}

const internalDeploymentHeader = "X-AISeed-Internal-Deployment"

type deploymentIDKey struct{}

func withDeploymentID(ctx context.Context, id uint) context.Context {
	return context.WithValue(ctx, deploymentIDKey{}, id)
}

func deploymentIDFrom(ctx context.Context) (uint, bool) {
	id, ok := ctx.Value(deploymentIDKey{}).(uint)
	return id, ok && id != 0
}

// WithPriorityClass names the class the request asks for, as a client's
// X-AISeed-Priority-Class header does; the caller's Source decides what
// the name may do (a batch's request runs at it).
func WithPriorityClass(name string) DoOption {
	return func(r *http.Request) {
		if name != "" {
			r.Header.Set(priorityClassHeader, name)
		}
	}
}

// Do posts body to path (a /v1 path) as caller's request and returns the
// response; the caller's Source says which entry the request stands for
// (a batch's, say). ctx bounds it, the wake hold included.
func (p *Proxy) Do(ctx context.Context, caller uxrecord.Caller, path string, body []byte, opts ...DoOption) InProcessReply {
	caller.ReceivedMS = time.Now().UnixMilli()
	reqCtx := uxrecord.WithCaller(ctx, caller)
	if caller.APIKeyID != 0 {
		// The key's scope now, not when the batch was created: an edit
		// applies to the requests still to send.
		identity, err := p.store.APIKeyScopeByID(caller.APIKeyID)
		if err != nil {
			return InProcessReply{Err: fmt.Errorf("read the API key's scope: %w", err)}
		}
		reqCtx = withKeyScope(reqCtx, identity)
	} else {
		reqCtx = withCallerScope(reqCtx, caller)
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, path, bytes.NewReader(body))
	if err != nil {
		return InProcessReply{Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	for _, opt := range opts {
		opt(req)
	}
	w := &replyWriter{header: http.Header{}, limit: inProcessReplyLimit}
	req = settleRequestID(req)
	p.serveAuthenticated(w, req)
	out := InProcessReply{Status: w.status, Body: w.body.Bytes(), TooLarge: w.tooLarge, RequestID: w.header.Get("X-Request-ID")}
	if out.Status == 0 && w.wrote {
		out.Status = http.StatusOK
	}
	if secs, err := strconv.Atoi(strings.TrimSpace(w.header.Get("Retry-After"))); err == nil && secs > 0 {
		out.RetryAfter = time.Duration(secs) * time.Second
	}
	if ctx.Err() != nil {
		out.Err = ctx.Err()
	}
	return out
}

// InternalTransport is an in-process HTTP transport for server-owned callers.
// It preserves streaming responses while entering serveAuthenticated directly;
// no listener, API key, or loopback request is involved.
func (p *Proxy) InternalTransport(caller uxrecord.Caller, deploymentID uint) http.RoundTripper {
	return internalTransport{proxy: p, caller: caller, deploymentID: deploymentID}
}

type internalTransport struct {
	proxy        *Proxy
	caller       uxrecord.Caller
	deploymentID uint
}

func (t internalTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.proxy == nil {
		return nil, errors.New("proxy is nil")
	}
	if req == nil {
		return nil, errors.New("request is nil")
	}
	ctx := uxrecord.WithCaller(req.Context(), t.caller)
	if t.caller.APIKeyID != 0 {
		identity, err := t.proxy.store.APIKeyScopeByID(t.caller.APIKeyID)
		if err != nil {
			return nil, fmt.Errorf("read the API key's scope: %w", err)
		}
		ctx = withKeyScope(ctx, identity)
	} else {
		ctx = withCallerScope(ctx, t.caller)
	}
	if t.deploymentID != 0 {
		ctx = withDeploymentID(ctx, t.deploymentID)
	}
	req = req.WithContext(ctx)
	pr, pw := io.Pipe()
	w := &streamWriter{header: make(http.Header), pipe: pw, ready: make(chan struct{})}
	go func() {
		t.proxy.serveAuthenticated(w, req)
		w.close()
	}()
	select {
	case <-w.ready:
		status := w.status
		if status == 0 {
			status = http.StatusOK
		}
		return &http.Response{
			StatusCode: status,
			Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
			Header:     w.header,
			Body:       pr,
			Request:    req,
		}, nil
	case <-req.Context().Done():
		_ = pw.CloseWithError(req.Context().Err())
		return nil, req.Context().Err()
	}
}

type streamWriter struct {
	header http.Header
	status int
	pipe   *io.PipeWriter
	ready  chan struct{}
	once   sync.Once
	mu     sync.Mutex
}

func (w *streamWriter) Header() http.Header { return w.header }

func (w *streamWriter) signal() { w.once.Do(func() { close(w.ready) }) }

func (w *streamWriter) WriteHeader(status int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status != 0 {
		return
	}
	w.status = status
	w.signal()
}

func (w *streamWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	if w.status == 0 {
		w.status = http.StatusOK
		w.signal()
	}
	w.mu.Unlock()
	return w.pipe.Write(b)
}

func (w *streamWriter) Flush() {
	w.mu.Lock()
	if w.status == 0 {
		w.status = http.StatusOK
		w.signal()
	}
	w.mu.Unlock()
}

func (w *streamWriter) close() {
	w.mu.Lock()
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.signal()
	w.mu.Unlock()
	_ = w.pipe.Close()
}

var errReplyTooLarge = errors.New("response too large")

// replyWriter keeps a response in memory up to a limit.
type replyWriter struct {
	header   http.Header
	status   int
	wrote    bool
	body     bytes.Buffer
	limit    int
	tooLarge bool
}

func (w *replyWriter) Header() http.Header { return w.header }

func (w *replyWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *replyWriter) Write(b []byte) (int, error) {
	w.wrote = true
	if w.tooLarge {
		return 0, errReplyTooLarge
	}
	if w.body.Len()+len(b) > w.limit {
		w.tooLarge = true
		return 0, errReplyTooLarge
	}
	return w.body.Write(b)
}

func (w *replyWriter) Flush() {}
