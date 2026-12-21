package proxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpaqueRetryPreservesBinaryBodyAcrossDifferentModelNames(t *testing.T) {
	for _, failure := range []struct {
		name string
		err  error
	}{
		{"tunnel", &tunnelOpenError{err: errors.New("offline")}},
		{"no-response", io.ErrUnexpectedEOF},
	} {
		t.Run(failure.name, func(t *testing.T) {
			payload := bytes.Repeat([]byte{0, 0xff, 'm', 'o', 'd', 'e', 'l', '\n'}, bodyMemoryThreshold)
			body, err := newReplayBodyFromReader(bytes.NewReader(payload), DefaultMaxBodyBytes)
			if err != nil {
				t.Fatal(err)
			}
			defer body.Close()
			if body.file == nil {
				t.Fatal("expected a disk-backed upload")
			}
			b := newBalancer(nil)
			candidates := []candidate{{instanceUUID: "a", nodeUUID: "node", modelName: "/models/a"}, {instanceUUID: "b", nodeUUID: "node", modelName: "/models/b"}}
			a := &routeAttempt{candidates: candidates, current: leaseOf(b.pickFailover(candidates, nil, nil, admission{})), tried: map[string]bool{"a": true}, attempts: 1, policy: "failover", modelName: "/models/a"}
			calls := 0
			transport := &retryTransport{balancer: b, hub: readinessTestHub{online: map[string]bool{"node": true}}, base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				got, readErr := io.ReadAll(r.Body)
				_ = r.Body.Close()
				if readErr != nil || !bytes.Equal(got, payload) || r.ContentLength != int64(len(payload)) {
					t.Fatalf("attempt %d changed the upload: len=%d, err=%v", calls, len(got), readErr)
				}
				if calls == 1 {
					return nil, failure.err
				}
				if a.current.c.instanceUUID != "b" {
					t.Fatalf("retry selected %+v", a.current.c)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader([]byte{0xff, 0}))}, nil
			})}
			req := httptest.NewRequest(http.MethodPost, "http://proxy/predict", body.NewReader())
			req.ContentLength = int64(len(payload))
			req.GetBody = func() (io.ReadCloser, error) { return body.NewReader(), nil }
			ctx := context.WithValue(req.Context(), attemptKey, a)
			ctx = context.WithValue(ctx, targetKey, target{opaque: true})
			resp, err := transport.RoundTrip(req.WithContext(ctx))
			if err != nil {
				t.Fatal(err)
			}
			got, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			a.current.release(outcomeOK)
			if calls != 2 || !bytes.Equal(got, []byte{0xff, 0}) || len(a.renamed) != 0 {
				t.Fatalf("calls=%d response=%x renamed=%d", calls, got, len(a.renamed))
			}
			for id, state := range b.states {
				if state.inflight.total != 0 {
					t.Fatalf("%s leaked %d leases", id, state.inflight.total)
				}
			}
		})
	}
}
