package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestTenantLastAdminMustRemainActive(t *testing.T) {
	st, _, router := newSessionRouter(t)
	cookie, _ := sessionLogin(t, router, "aiseed-test-password-2026")
	user, sess, err := st.ManagementSessionByHash(store.HashToken(cookie.Value))
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{store.MembershipStatusLocked, store.MembershipStatusSuspended} {
		if _, err := st.UpdateTenantMember(sess.ActiveTenantID, user.ID, "", status, user.ID); !errors.Is(err, store.ErrTenantLastAdmin) {
			t.Errorf("last admin %s: %v", status, err)
		}
	}
	if _, _, err := st.ManagementSessionByHash(store.HashToken(cookie.Value)); err != nil {
		t.Errorf("failed update revoked session: %v", err)
	}
}

func TestTenantRevocationClosesIdleStreamsWithoutPolling(t *testing.T) {
	old := streamAuthRecheck
	streamAuthRecheck = time.Hour
	defer func() { streamAuthRecheck = old }()
	for _, path := range []string{"/api/v1/ai/ask", "/api/v1/events"} {
		t.Run(path, func(t *testing.T) {
			st, signer, login := newSessionRouter(t)
			cookie, bearer := sessionLogin(t, login, "aiseed-test-password-2026")
			user, sess, err := st.ManagementSessionByHash(store.HashToken(cookie.Value))
			if err != nil {
				t.Fatal(err)
			}
			recoveryID := user.ID
			if path == "/api/v1/ai/ask" {
				bearer, err = managementSessionTestToken(t, st, signer, auth.Claims{Username: "ordinary-admin", Role: "user", TenantRole: auth.TenantRoleAdmin})
				if err != nil {
					t.Fatal(err)
				}
				user = &store.User{}
				if err := st.DB().Where("username = ?", "ordinary-admin").First(user).Error; err != nil {
					t.Fatal(err)
				}
			}
			ai := &fakeAI{available: true, hold: make(chan struct{}), stopped: make(chan struct{})}
			srv := newIPv4TestServer(t, Router(Deps{Store: st, AuthSigner: signer, Bus: st.Bus, AI: ai}))
			defer srv.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			method := http.MethodGet
			var body io.Reader
			if path == "/api/v1/ai/ask" {
				method = http.MethodPost
				body = strings.NewReader(`{"task":"ask","question":"what is running?"}`)
			}
			req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, body)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+bearer)
			req.Header.Set("Accept", "text/event-stream")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("stream status %d", resp.StatusCode)
			}
			if method == http.MethodPost {
				if _, err := st.UpdateTenantMember(sess.ActiveTenantID, user.ID, store.TenantRoleViewer, "", recoveryID); err != nil {
					t.Fatal(err)
				}
			} else if err := st.UpdateTenantStatus(sess.ActiveTenantID, store.TenantStatusSuspended, user.ID); err != nil {
				t.Fatal(err)
			}
			st.Bus.PublishChange("setting", "after-revocation", "updated")
			rest, err := io.ReadAll(resp.Body)
			if err != nil || strings.Contains(string(rest), "after-revocation") {
				t.Fatalf("revoked stream: %q err=%v", rest, err)
			}
			if method == http.MethodPost {
				select {
				case <-ai.stopped:
				case <-ctx.Done():
					t.Error("model request did not stop")
				}
			}
		})
	}
}
