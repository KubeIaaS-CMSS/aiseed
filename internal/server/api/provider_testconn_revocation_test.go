package api

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/provider"
	"aiseed.ai/aiseed/internal/server/provider/testconn"
	"aiseed.ai/aiseed/internal/server/store"
)

// A connection test can wait on a slow provider for minutes. When the login
// that started it is revoked while it runs, the run must be cancelled and no
// further frames streamed to a caller who can no longer ask.
func TestProviderTestStreamCancelsWhenCallerRevoked(t *testing.T) {
	old := streamAuthRecheck
	streamAuthRecheck = 20 * time.Millisecond
	defer func() { streamAuthRecheck = old }()

	st, signer, base := newSessionRouter(t)
	cookie, bearer := sessionLogin(t, base, "aiseed-test-password-2026")

	entered := make(chan struct{})
	cancelled := make(chan struct{})
	svc := provider.NewService(nil, nil)
	svc.SetDriver(&testconnDriver{})
	svc.SetConnectionTestRunner(&testconn.Runner{
		Now: func() time.Time { return testconnNow },
		LookupHost: func(ctx context.Context, _ string) ([]string, error) {
			close(entered)
			<-ctx.Done()
			close(cancelled)
			return nil, ctx.Err()
		},
		Dial:   func(context.Context, string, string) (net.Conn, error) { return nil, io.EOF },
		Proxy:  func(*http.Request) (*url.URL, error) { return nil, nil },
		Getenv: func(string) string { return "" },
		HTTPClient: &http.Client{Transport: testconnRoundTrip(func(*http.Request) (*http.Response, error) {
			return nil, io.EOF
		})},
	})
	srv := httptest.NewServer(Router(Deps{Store: st, AuthSigner: signer, Bus: st.Bus, Providers: svc}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api/v1/providers/test",
		strings.NewReader(`{"kind":"api-testconn-provider","endpoint":"http://cloud.example:8080","api_key":"typed-key"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status = %d", resp.StatusCode)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("connection test never started")
	}
	if err := st.DeleteManagementSession(store.HashToken(cookie.Value)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal("revoked connection test kept running")
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read stream: %v", err)
	}
	if strings.Contains(string(body), "event: done") {
		t.Fatalf("revoked stream delivered a done frame: %q", body)
	}
}
