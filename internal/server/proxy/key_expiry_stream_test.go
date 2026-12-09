package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestInferenceStreamContinuesAcrossKeyExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rig := newKeyScopeRigWithHub(t, readinessTestHub{online: map[string]bool{"node-scope": true}})
		key, err := rig.st.CreateAPIKey("stream", 7)
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(time.Second)
		if err := rig.st.DB().Model(&store.APIKey{}).Where("prefix = ?", auth.PrefixOf(key)).Update("expires_at", deadline).Error; err != nil {
			t.Fatal(err)
		}
		reader, writer := io.Pipe()
		defer reader.Close()
		defer writer.Close()
		rig.p.rp.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			var req struct {
				Model  string
				Stream bool
			}
			if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" ||
				json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "alpha" {
				t.Errorf("unexpected upstream request %s %s: %+v", r.Method, r.URL.Path, req)
				return nil, errors.New("unexpected upstream request")
			}
			if req.Stream {
				return &http.Response{Request: r, StatusCode: 200, ContentLength: -1, Body: reader, Header: http.Header{"Content-Type": {"text/event-stream"}}}, nil
			}
			body := strings.NewReader(`{"choices":[{"finish_reason":"stop"}]}`)
			return &http.Response{Request: r, StatusCode: 200, ContentLength: int64(body.Len()), Body: io.NopCloser(body), Header: http.Header{"Content-Type": {"application/json"}}}, nil
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"alpha","messages":[],"stream":true}`))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			rig.p.Handler().ServeHTTP(rec, req)
		}()
		wrote := make(chan error, 1)
		go func() {
			_, err := io.WriteString(writer, "data: {\"choices\":[{\"delta\":{\"content\":\"before cutoff\"}}]}\n\n")
			wrote <- err
		}()
		synctest.Wait()
		select {
		case err := <-wrote:
			if err != nil || rec.Code != http.StatusOK || !rec.Flushed || !strings.Contains(rec.Body.String(), "before cutoff") {
				t.Fatalf("first chunk: status=%d, body=%q, write=%v", rec.Code, rec.Body, err)
			}
		default:
			t.Fatalf("first chunk was not forwarded: status=%d, body=%q", rec.Code, rec.Body)
		}
		time.Sleep(time.Until(deadline))
		if status, body := rig.chat(t, key, "alpha"); status != http.StatusUnauthorized {
			t.Fatalf("new request at expiry: %d %s", status, body)
		}
		if probe := rig.p.Probe(t.Context(), rig.alpha, "/v1/chat/completions", map[string]any{"messages": []any{}}); probe.HTTPStatus != http.StatusOK {
			t.Fatalf("internal probe at expiry: %+v", probe)
		}
		if _, err := io.WriteString(writer, "data: {\"choices\":[{\"delta\":{\"content\":\"after cutoff\"}}]}\n\ndata: [DONE]\n\n"); err != nil {
			t.Fatal(err)
		}
		_ = writer.Close()
		<-done
		if !strings.Contains(rec.Body.String(), "after cutoff") || !strings.Contains(rec.Body.String(), "data: [DONE]") {
			t.Fatalf("stream did not complete: %s", rec.Body)
		}
	})
}

func TestRealtimeConnectionContinuesAcrossKeyExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		engine := startPipeHTTP(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/realtime" || r.URL.Query().Get("model") != "alpha" {
				t.Errorf("unexpected realtime request %s", r.URL)
				http.NotFound(w, r)
				return
			}
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Errorf("engine handshake: %v", err)
				return
			}
			defer ws.CloseNow()
			for i := 0; i < 2; i++ {
				kind, payload, err := ws.Read(r.Context())
				if err != nil {
					t.Errorf("engine read: %v", err)
					return
				}
				if err := ws.Write(r.Context(), kind, payload); err != nil {
					t.Errorf("engine write: %v", err)
					return
				}
			}
		}))
		rig := newKeyScopeRigWithHub(t, realtimePipeTunnel{engine})
		key, err := rig.st.CreateAPIKey("realtime", 7)
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(time.Second)
		if err := rig.st.DB().Model(&store.APIKey{}).Where("prefix = ?", auth.PrefixOf(key)).Update("expires_at", deadline).Error; err != nil {
			t.Fatal(err)
		}
		front := startPipeHTTP(t, rig.p.Handler())
		transport := &http.Transport{DialContext: front.dial}
		defer transport.CloseIdleConnections()
		options := &websocket.DialOptions{
			HTTPClient: &http.Client{Transport: transport},
			HTTPHeader: http.Header{"Authorization": {"Bearer " + key}},
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		const addr = "ws://gateway.test/v1/realtime?model=alpha"
		ws, resp, err := websocket.Dial(ctx, addr, options)
		if err != nil {
			t.Fatalf("first handshake: response=%v, err=%v", resp, err)
		}
		defer ws.CloseNow()
		echo := func(msg string) {
			t.Helper()
			if err := ws.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
				t.Fatalf("write %q: %v", msg, err)
			}
			kind, payload, err := ws.Read(ctx)
			if err != nil || kind != websocket.MessageText || string(payload) != msg {
				t.Fatalf("echo %q = %v %q %v", msg, kind, payload, err)
			}
		}
		echo("before cutoff")
		time.Sleep(time.Until(deadline))
		if retry, response, err := websocket.Dial(ctx, addr, options); err == nil || response == nil || response.StatusCode != http.StatusUnauthorized {
			if retry != nil {
				_ = retry.CloseNow()
			}
			t.Fatalf("reconnect at expiry: response=%v, err=%v", response, err)
		}
		echo("after cutoff")
	})
}

// Pipe listeners run real HTTP and WebSocket handshakes on the synctest clock.
type pipeHTTPListener struct {
	in   chan net.Conn
	done chan struct{}
	once sync.Once
}

func startPipeHTTP(t *testing.T, handler http.Handler) *pipeHTTPListener {
	t.Helper()
	l := &pipeHTTPListener{in: make(chan net.Conn), done: make(chan struct{})}
	server := &http.Server{Handler: handler}
	go func() { _ = server.Serve(l) }()
	t.Cleanup(func() { _ = server.Close() })
	return l
}

func (l *pipeHTTPListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.in:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *pipeHTTPListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *pipeHTTPListener) Addr() net.Addr { return &net.TCPAddr{} }

func (l *pipeHTTPListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.in <- server:
		return client, nil
	case <-ctx.Done():
		_ = client.Close()
		_ = server.Close()
		return nil, ctx.Err()
	case <-l.done:
		_ = client.Close()
		_ = server.Close()
		return nil, net.ErrClosed
	}
}

type realtimePipeTunnel struct{ l *pipeHTTPListener }

func (h realtimePipeTunnel) Online(uuid string) bool { return uuid == "node-scope" }

func (h realtimePipeTunnel) OpenTunnel(ctx context.Context, uuid, dst string) (net.Conn, error) {
	if !h.Online(uuid) || dst != "127.0.0.1:30000" {
		return nil, errors.New("unexpected realtime tunnel target")
	}
	return h.l.dial(ctx, "", "")
}
