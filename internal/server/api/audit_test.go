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

func TestAuditRoutesScopeTenantAndPlatformReads(t *testing.T) {
	st, err := store.Open("file:audit_api_"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	signer, err := auth.NewTokenSigner("audit-api-secret", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	admin := store.User{Username: "admin", Role: "admin"}
	if err := st.DB().Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureDefaultMembership(&admin); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendAuditEvent(&store.AuditEvent{TenantID: 1, ActorTenantID: 1, Action: "tenant.visible", ResultCode: "OK"}); err != nil {
		t.Fatal(err)
	}
	token, err := managementSessionTestToken(t, st, signer, auth.Claims{Username: admin.Username, Role: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateTenant("other", "Other", admin.ID, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AppendAuditEvent(&store.AuditEvent{TenantID: other.ID, ActorTenantID: other.ID, Action: "other.hidden", ResultCode: "OK"}); err != nil {
		t.Fatal(err)
	}
	router := Router(Deps{AuthSigner: signer, Store: st})
	do := func(path string, capability ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		if len(capability) != 0 {
			req.Header.Set("X-Aiseed-Platform-Capability", capability[0])
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	if rec := do("/api/v1/tenant/audit"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "tenant.visible") || strings.Contains(rec.Body.String(), "other.hidden") {
		t.Fatalf("tenant audit status=%d body=%s", rec.Code, rec.Body)
	}
	if rec := do("/api/v1/platform/audit?target_tenant_id=1&reason=incident+review", platformTestCapability(t, router, token, auth.PlatformTenantAudit, 1, "incident review")); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "tenant.visible") || strings.Contains(rec.Body.String(), "other.hidden") {
		t.Fatalf("platform audit status=%d body=%s", rec.Code, rec.Body)
	}
	if rec := do("/api/v1/platform/audit?target_tenant_id="+stringID(other.ID)+"&reason=incident+review", platformTestCapability(t, router, token, auth.PlatformTenantAudit, other.ID, "incident review")); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "other.hidden") || strings.Contains(rec.Body.String(), "tenant.visible") {
		t.Fatalf("other platform audit status=%d body=%s", rec.Code, rec.Body)
	}
}

func TestPlatformAuditRequiresExplicitReasonAndTarget(t *testing.T) {
	st, err := store.Open("file:audit_api_requirements_"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	signer, err := auth.NewTokenSigner("audit-api-requirements-secret", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	admin := store.User{Username: "admin", Role: "admin"}
	if err := st.DB().Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureDefaultMembership(&admin); err != nil {
		t.Fatal(err)
	}
	token, err := managementSessionTestToken(t, st, signer, auth.Claims{Username: admin.Username, Role: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	router := Router(Deps{AuthSigner: signer, Store: st})
	do := func(path, reason string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		if reason != "" {
			req.Header.Set("X-Aiseed-Access-Reason", reason)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	if rec := do("/api/v1/platform/audit?target_tenant_id=1", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing reason status=%d body=%s", rec.Code, rec.Body)
	}
	if rec := do("/api/v1/platform/audit?reason=review", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing target status=%d body=%s", rec.Code, rec.Body)
	}
}

func TestPlatformRoutesRequirePlatformRole(t *testing.T) {
	st, err := store.Open("file:audit_platform_role_"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	signer, err := auth.NewTokenSigner("audit-platform-role-secret", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	user := store.User{Username: "tenant-admin", Role: "user"}
	if err := st.DB().Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureDefaultMembership(&user); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Model(&store.TenantMembership{}).
		Where("tenant_id = ? AND user_id = ?", 1, user.ID).
		Update("role", store.TenantRoleAdmin).Error; err != nil {
		t.Fatal(err)
	}
	token, err := managementSessionTestToken(t, st, signer, auth.Claims{
		Username:   user.Username,
		Role:       user.Role,
		TenantRole: store.TenantRoleAdmin,
	})
	if err != nil {
		t.Fatal(err)
	}
	router := Router(Deps{AuthSigner: signer, Store: st})
	for _, path := range []string{
		"/api/v1/platform/tenants?reason=review",
		"/api/v1/platform/audit?target_tenant_id=1&reason=review",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s status=%d body=%s", path, rec.Code, rec.Body)
		}
	}
}
