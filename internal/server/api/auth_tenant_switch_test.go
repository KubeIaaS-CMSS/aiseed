package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/store"
)

func tenantTestLoginToken(t *testing.T, rig *tokenRig) string {
	t.Helper()
	rec := rig.do("", http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"aiseed-test-password-2026"}`)
	var body struct {
		Token string `json:"token"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Token == "" {
		t.Fatalf("independent test login failed: status=%d", rec.Code)
	}
	return body.Token
}

func tenantSwitchFixture(t *testing.T, rig *tokenRig) (string, *http.Cookie, *store.ManagementSession, store.Tenant) {
	t.Helper()
	login := rig.do("", http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"aiseed-test-password-2026"}`)
	var body struct {
		Token string `json:"token"`
	}
	if login.Code != http.StatusOK || json.Unmarshal(login.Body.Bytes(), &body) != nil || body.Token == "" || len(login.Result().Cookies()) != 1 {
		t.Fatalf("source login failed: status=%d", login.Code)
	}
	cookie := login.Result().Cookies()[0]
	user, session, err := rig.st.ManagementSessionByHash(store.HashToken(cookie.Value))
	if err != nil {
		t.Fatal(err)
	}
	second := store.Tenant{Slug: "switch-target", Name: "Switch target", Status: store.TenantStatusActive}
	if err := rig.st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	if err := rig.st.DB().Create(&store.TenantMembership{TenantID: second.ID, UserID: user.ID, Role: store.TenantRoleViewer, Status: store.MembershipStatusActive, Version: 3}).Error; err != nil {
		t.Fatal(err)
	}
	return body.Token, cookie, session, second
}

func TestTenantSwitchRevokesSourceCredentialsAndPreservesOtherLogins(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	source, cookie, oldSession, second := tenantSwitchFixture(t, rig)
	absolute := time.Now().UTC().Add(20 * time.Minute)
	if err := rig.st.DB().Model(oldSession).Update("absolute_expires_at", absolute).Error; err != nil {
		t.Fatal(err)
	}
	sub := rig.st.Bus.Subscribe(8, "management-session")
	defer sub.Close()
	rec := rig.do(source, http.MethodPost, "/api/v1/auth/tenant/switch", fmt.Sprintf(`{"tenant_id":%d}`, second.ID))
	var out struct {
		Token             string `json:"token"`
		TenantID          uint   `json:"tenant_id"`
		MembershipVersion uint64 `json:"membership_version"`
		Role              string `json:"role"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.Token == "" || out.TenantID != second.ID || out.MembershipVersion != 3 || out.Role != store.TenantRoleViewer {
		t.Fatalf("switch response did not bind the selected membership: status=%d", rec.Code)
	}
	if old := rig.do(source, http.MethodGet, "/api/v1/auth/me", ""); old.Code != http.StatusUnauthorized {
		t.Errorf("source bearer survived tenant switch: status=%d", old.Code)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req.AddCookie(cookie)
	oldCookie := httptest.NewRecorder()
	rig.h.ServeHTTP(oldCookie, req)
	if oldCookie.Code != http.StatusUnauthorized {
		t.Errorf("source cookie survived tenant switch: status=%d", oldCookie.Code)
	}
	if other := rig.do(rig.session, http.MethodGet, "/api/v1/auth/me", ""); other.Code != http.StatusOK {
		t.Errorf("independent login was revoked: status=%d", other.Code)
	}
	if selected := rig.do(out.Token, http.MethodGet, "/api/v1/auth/tenants", ""); selected.Code != http.StatusOK || !strings.Contains(selected.Body.String(), fmt.Sprintf(`"active_tenant_id":%d`, second.ID)) {
		t.Errorf("new session did not authenticate for target tenant: status=%d body=%s", selected.Code, selected.Body)
	}
	newCookies := rec.Result().Cookies()
	if len(newCookies) != 1 {
		t.Fatal("switch did not issue exactly one session cookie")
	}
	_, current, err := rig.st.ManagementSessionByHash(store.HashToken(newCookies[0].Value))
	if err != nil || !current.AbsoluteExpiresAt.Equal(absolute) || current.ExpiresAt.After(absolute) {
		t.Errorf("tenant switch extended the absolute login lifetime: session=%+v err=%v", current, err)
	}
	select {
	case event := <-sub.C():
		if event.Key != oldSession.TokenHash || event.Reason != "tenant-switched" {
			t.Errorf("wrong source-session revocation event: %+v", event)
		}
	default:
		t.Error("no revocation event was published for open streams")
	}
	if replay := rig.do(source, http.MethodPost, "/api/v1/auth/tenant/switch", fmt.Sprintf(`{"tenant_id":%d}`, second.ID)); replay.Code != http.StatusUnauthorized {
		t.Errorf("revoked source session replayed a switch: status=%d", replay.Code)
	}
}

func TestTenantSwitchRollsBackNewSessionWhenSourceRevocationFails(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	source, _, _, second := tenantSwitchFixture(t, rig)
	want := errors.New("injected source session revocation failure")
	if err := rig.st.DB().Callback().Delete().After("gorm:delete").Register("test:fail_source_revocation", func(tx *gorm.DB) {
		if tx.Statement.Table == "management_sessions" && tx.RowsAffected > 0 {
			tx.AddError(want)
		}
	}); err != nil {
		t.Fatal(err)
	}
	sub := rig.st.Bus.Subscribe(8, "management-session")
	defer sub.Close()
	rec := rig.do(source, http.MethodPost, "/api/v1/auth/tenant/switch", fmt.Sprintf(`{"tenant_id":%d}`, second.ID))
	if rec.Code != http.StatusServiceUnavailable || len(rec.Result().Cookies()) != 0 || strings.Contains(rec.Body.String(), `"token":`) {
		t.Errorf("failed revocation issued a session: status=%d", rec.Code)
	}
	var count int64
	if err := rig.st.DB().Model(&store.ManagementSession{}).Count(&count).Error; err != nil || count != 2 {
		t.Errorf("failed switch left a new session or removed an existing login: count=%d err=%v", count, err)
	}
	if old := rig.do(source, http.MethodGet, "/api/v1/auth/me", ""); old.Code != http.StatusOK {
		t.Errorf("failed switch revoked the source login: status=%d", old.Code)
	}
	select {
	case event := <-sub.C():
		t.Errorf("failed transaction published revocation: %+v", event)
	default:
	}
}

func TestTenantSwitchRejectsMissingOrZeroTarget(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	for _, body := range []string{`{}`, `{"tenant_id":0}`} {
		rec := rig.do(rig.session, http.MethodPost, "/api/v1/auth/tenant/switch", body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"FIELD_INVALID"`) {
			t.Errorf("invalid switch target accepted: status=%d body=%s", rec.Code, rec.Body)
		}
	}
}
