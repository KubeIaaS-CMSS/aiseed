package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

type tenantRouteRoleRig struct {
	h      http.Handler
	st     *store.Store
	signer *auth.TokenSigner
}

func newTenantRouteRoleRig(t *testing.T) *tenantRouteRoleRig {
	t.Helper()
	st, err := store.Open("file:"+t.TempDir()+"/auth?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	signer, err := auth.NewTokenSigner("tenant-route-auth", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return &tenantRouteRoleRig{h: Router(Deps{Store: st, AuthSigner: signer}), st: st, signer: signer}
}

func (r *tenantRouteRoleRig) token(t *testing.T, role string) string {
	t.Helper()
	username := "tenant-" + strings.TrimPrefix(role, "tenant_")
	tok, err := managementSessionTestToken(t, r.st, r.signer, auth.Claims{
		Username:   username,
		Role:       "user",
		TenantRole: role,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (r *tenantRouteRoleRig) do(t *testing.T, token, method, path, body string) int {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec.Code
}

func TestTenantMutationRoutesUseTheMembershipRoleMatrix(t *testing.T) {
	trig := newTenantRouteRoleRig(t)
	viewer := trig.token(t, auth.TenantRoleViewer)
	operator := trig.token(t, auth.TenantRoleOperator)
	admin := trig.token(t, auth.TenantRoleAdmin)

	tests := []struct {
		name       string
		method     string
		path       string
		body       string
		minRole    string
		viewerCode int
	}{
		{name: "deployment evaluate", method: http.MethodPost, path: "/api/v1/evaluate", body: "{}", minRole: auth.TenantRoleOperator, viewerCode: http.StatusForbidden},
		{name: "image sync", method: http.MethodPost, path: "/api/v1/images/1/nodes/node-1/sync", body: "{}", minRole: auth.TenantRoleOperator, viewerCode: http.StatusForbidden},
		{name: "image sync retry", method: http.MethodPost, path: "/api/v1/images/1/nodes/node-1/sync/retry", body: "{}", minRole: auth.TenantRoleOperator, viewerCode: http.StatusForbidden},
		{name: "provider list", method: http.MethodGet, path: "/api/v1/providers", body: "", minRole: auth.TenantRoleViewer, viewerCode: http.StatusOK},
		{name: "provider instances", method: http.MethodGet, path: "/api/v1/providers/1/instances", body: "", minRole: auth.TenantRoleViewer, viewerCode: http.StatusOK},
		{name: "AI config test", method: http.MethodPost, path: "/api/v1/ai/configs/test", body: "{}", minRole: auth.TenantRoleAdmin, viewerCode: http.StatusForbidden},
		{name: "AI config models", method: http.MethodPost, path: "/api/v1/ai/configs/models", body: "{}", minRole: auth.TenantRoleAdmin, viewerCode: http.StatusForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := trig.do(t, viewer, tc.method, tc.path, tc.body); got != tc.viewerCode {
				t.Fatalf("viewer status = %d, want %d", got, tc.viewerCode)
			}
			if got := trig.do(t, operator, tc.method, tc.path, tc.body); (tc.minRole == auth.TenantRoleOperator && got == http.StatusForbidden) || (tc.minRole == auth.TenantRoleAdmin && got != http.StatusForbidden) {
				t.Fatalf("operator status = %d for minimum role %s", got, tc.minRole)
			}
			if got := trig.do(t, admin, tc.method, tc.path, tc.body); got == http.StatusForbidden {
				t.Fatalf("admin unexpectedly forbidden: %d", got)
			}
		})
	}
}
