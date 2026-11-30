package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

// /metrics is anonymous (a scraper holds no session) and answers the wired
// exposition as Prometheus text. It stays registered even when nothing is
// wired, so the route inventory and the platform limit's allowlist agree about
// what this server serves; that state answers 503 rather than 404.
func TestMetricsRoute(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "business.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	signer, err := auth.NewTokenSigner("metrics-route-secret", time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("wired", func(t *testing.T) {
		deps := Deps{Store: st, AuthSigner: signer}
		deps.GatewayStatus.Metrics = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
			_, _ = w.Write([]byte("# TYPE aiseed_proxy_requests_total counter\naiseed_proxy_requests_total{deployment=\"1\",node=\"server\"} 3\n"))
		}
		rec := httptest.NewRecorder()
		Router(deps).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("/metrics = %d %s, want 200", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain; version=0.0.4") {
			t.Fatalf("Content-Type = %q, want the Prometheus text type", got)
		}
		if !strings.Contains(rec.Body.String(), `aiseed_proxy_requests_total{deployment="1",node="server"} 3`) {
			t.Fatalf("/metrics body = %q", rec.Body.String())
		}
	})

	t.Run("unwired", func(t *testing.T) {
		rec := httptest.NewRecorder()
		Router(Deps{Store: st, AuthSigner: signer}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("/metrics without an exposition = %d, want 503", rec.Code)
		}
	})
}
