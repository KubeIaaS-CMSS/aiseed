package app

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A product error's code and parameters reach the request's access log line
// through every writer the real router wraps around the response, so a
// refusal's reason is in the server log after the client has dismissed it.
func TestAccessLogCarriesTheProductErrorThroughTheRouter(t *testing.T) {
	var logs strings.Builder
	log := slog.New(slog.NewTextHandler(&logs, nil))
	dir := t.TempDir()
	application, err := New(Config{MetricsVictoriaMetricsURL: startTestVM(t), LogsVictoriaLogsURL: startTestVL(t), Addr: "127.0.0.1:0", DataDir: dir, DBPath: dir + "/aiseed.db", AdminUser: "admin", AdminPassword: "aiseed-test-password-2026"}, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { application.proxy.Close() })
	// The app is never run, so nothing else stops it: in the clustered build
	// its database process would keep writing into the temporary directory
	// while the test removes it.
	t.Cleanup(func() {
		if err := application.Close(); err != nil {
			t.Errorf("app.Close: %v", err)
		}
	})

	logs.Reset()
	rec := httptest.NewRecorder()
	application.http.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/nodes", nil))
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"code":"AUTHENTICATION_REQUIRED"`) {
		t.Fatalf("response %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(logs.String(), `msg="http request"`) || !strings.Contains(logs.String(), "path=/api/v1/nodes status=401") || !strings.Contains(logs.String(), "code=AUTHENTICATION_REQUIRED") {
		t.Fatalf("access log:\n%s", logs.String())
	}

}
