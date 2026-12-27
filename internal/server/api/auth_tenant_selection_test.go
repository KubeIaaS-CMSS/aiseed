package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/store"
)

func TestTenantSelectionSessionCannotReachManagementResources(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	_, enrollment, err := rig.st.RotateNodeEnrollment()
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, second := tenantSwitchFixture(t, rig)
	login := rig.do("", http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"aiseed-test-password-2026"}`)
	var out struct {
		Token string `json:"token"`
	}
	if login.Code != http.StatusOK || json.Unmarshal(login.Body.Bytes(), &out) != nil || len(login.Result().Cookies()) != 1 {
		t.Fatalf("selection login failed: status=%d", login.Code)
	}
	cookie := login.Result().Cookies()[0]
	for _, cookieAuth := range []bool{false, true} {
		for _, route := range []struct{ method, path, body string }{
			{http.MethodGet, "/api/v1/platform/tenants?reason=review", ""},
			{http.MethodPost, "/api/v1/platform/tenants?reason=review", `{"slug":"blocked","name":"Blocked"}`},
			{http.MethodPatch, "/api/v1/platform/tenants/1?reason=review", `{"status":"active"}`},
			{http.MethodGet, "/api/v1/platform/audit?target_tenant_id=1&reason=review", ""},
			{http.MethodGet, "/api/v1/node-enrollment", ""},
			{http.MethodPost, "/api/v1/node-enrollment", `{}`},
			{http.MethodDelete, "/api/v1/node-enrollment", ""},
			{http.MethodGet, "/api/v1/plugins", ""},
			{http.MethodGet, "/api/v1/plugins/catalog", ""},
			{http.MethodPost, "/api/v1/plugins/install", ""},
			{http.MethodGet, "/api/v1/metrics/plugins", ""},
			{http.MethodGet, "/api/v1/nodes", ""},
			{http.MethodPost, "/api/v1/apikeys", `{"name":"forbidden"}`},
			{http.MethodPost, "/api/v1/platform-tokens", `{"name":"forbidden"}`},
			{http.MethodPost, "/api/v1/mcp", `{}`},
			{http.MethodGet, "/api/v1/events", ""},
		} {
			req := httptest.NewRequest(route.method, route.path, strings.NewReader(route.body))
			if cookieAuth {
				req.AddCookie(cookie)
			} else {
				req.Header.Set("Authorization", "Bearer "+out.Token)
			}
			rec := httptest.NewRecorder()
			rig.h.ServeHTTP(rec, req)
			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"TENANT_SWITCH_REQUIRED"`) {
				t.Errorf("cookie=%t %s %s: status=%d body=%s", cookieAuth, route.method, route.path, rec.Code, rec.Body)
			}
		}
	}
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/auth/me"},
		{http.MethodGet, "/api/v1/auth/tenants"},
		{http.MethodPost, "/api/v1/auth/activity"},
	} {
		rec := rig.do(out.Token, route.method, route.path, "")
		if rec.Code != http.StatusOK && rec.Code != http.StatusNoContent {
			t.Errorf("selection self-service blocked: %s status=%d", route.path, rec.Code)
		}
	}
	var tokens int64
	if err := rig.st.DB().Model(&store.PlatformToken{}).Count(&tokens).Error; err != nil || tokens != 0 {
		t.Errorf("selection session minted a token: count=%d err=%v", tokens, err)
	}
	current, err := rig.st.NodeEnrollmentStatus()
	if err != nil || !current.Enabled || current.TokenPrefix != enrollment.TokenPrefix {
		t.Errorf("selection session changed enrollment state: enabled=%t err=%v", current.Enabled, err)
	}
	if rec := rig.do(out.Token, http.MethodPost, "/api/v1/auth/tenant/switch", fmt.Sprintf(`{"tenant_id":%d}`, second.ID)); rec.Code != http.StatusOK {
		t.Errorf("selection session could not recover: status=%d body=%s", rec.Code, rec.Body)
	}
}
