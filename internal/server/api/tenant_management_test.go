package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestTenantMemberManagementRequiresTenantAdminAndRevokesSessions(t *testing.T) {
	st, err := store.Open("file:tenant_management_"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	signer, err := auth.NewTokenSigner("tenant-management-secret", time.Hour)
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
	member := store.User{Username: "member", Role: "user"}
	if err := st.DB().Create(&member).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Create(&store.TenantMembership{TenantID: 1, UserID: member.ID, Role: store.TenantRoleViewer, Status: store.MembershipStatusActive, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	token, err := managementSessionTestToken(t, st, signer, auth.Claims{Username: admin.Username, Role: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	router := Router(Deps{AuthSigner: signer, Store: st})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tenant/members", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("members status=%d body=%s", rec.Code, rec.Body)
	}
	var list struct {
		Items []store.TenantMemberView `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Items) != 2 {
		t.Fatalf("members=%s err=%v", rec.Body, err)
	}

	req = httptest.NewRequest(http.MethodPatch, "/api/v1/tenant/members/"+stringID(member.ID), strings.NewReader(`{"role":"tenant_operator"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("update status=%d body=%s", rec.Code, rec.Body)
	}
	var sessions int64
	if err := st.DB().Model(&store.ManagementSession{}).Where("user_id = ? AND active_tenant_id = ?", member.ID, 1).Count(&sessions).Error; err != nil {
		t.Fatal(err)
	}
	if sessions != 0 {
		t.Fatalf("member sessions remain after role change: %d", sessions)
	}
}

func TestTenantRecoveryAdminCannotBeDisabledByAnotherTenantAdmin(t *testing.T) {
	st, signer, router := newSessionRouter(t)
	cookie, _ := sessionLogin(t, router, "aiseed-test-password-2026")
	recovery, session, err := st.ManagementSessionByHash(store.HashToken(cookie.Value))
	if err != nil {
		t.Fatal(err)
	}
	actor, err := managementSessionTestToken(t, st, signer, auth.Claims{Username: "delegated-admin", Role: "user", TenantRole: auth.TenantRoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"status":"suspended"}`, `{"status":"locked"}`, `{"role":"tenant_viewer"}`} {
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/tenant/members/"+stringID(recovery.ID), strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+actor)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"TENANT_RECOVERY_ADMIN"`) {
			t.Errorf("PATCH %s: status=%d body=%s", body, rec.Code, rec.Body)
		}
	}
	current, err := st.TenantMembershipForUser(recovery.ID, session.ActiveTenantID)
	if err != nil || current.Role != store.TenantRoleAdmin || current.Version != session.MembershipVersion {
		t.Fatalf("recovery membership changed: %+v, err=%v", current, err)
	}
	if _, _, err := st.ManagementSessionByHash(store.HashToken(cookie.Value)); err != nil {
		t.Fatalf("rejected change revoked the recovery session: %v", err)
	}
}

func TestTenantQuotaAndGrantManagementWire(t *testing.T) {
	st, err := store.Open("file:tenant_quota_"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	signer, err := auth.NewTokenSigner("tenant-quota-secret", time.Hour)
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
	node, err := st.RegisterNode("grant-node", "grant-token", "node")
	if err != nil {
		t.Fatal(err)
	}
	token, err := managementSessionTestToken(t, st, signer, auth.Claims{Username: admin.Username, Role: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	router := Router(Deps{AuthSigner: signer, Store: st})
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Aiseed-Access-Reason", "tenant lifecycle test")
		req.Header.Set("X-Correlation-ID", "tenant-management-test")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	if rec := do(http.MethodPut, "/api/v1/tenant/quotas", `{"dimension":"deployments","limit":3}`); rec.Code != http.StatusOK {
		t.Fatalf("quota status=%d body=%s", rec.Code, rec.Body)
	}
	if rec := do(http.MethodGet, "/api/v1/tenant/quotas", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"dimension":"deployments"`) || !strings.Contains(rec.Body.String(), `"limit":3`) {
		t.Fatalf("quota list status=%d body=%s", rec.Code, rec.Body)
	}
	capability := platformTestCapability(t, router, token, auth.PlatformTenantGrants, 1, "tenant lifecycle test")
	if rec := platformTestRequest(router, token, capability, http.MethodPut, "/api/v1/platform/tenants/1/grants", `{"resource_type":"node","resource_id":`+stringID(node.ID)+`,"actions":["read","use"]}`, "tenant lifecycle test"); rec.Code != http.StatusOK {
		t.Fatalf("platform grant status=%d body=%s", rec.Code, rec.Body)
	}
	if rec := do(http.MethodPut, "/api/v1/tenant/grants", `{"resource_type":"node","resource_id":`+stringID(node.ID)+`,"actions":["read"]}`); rec.Code != http.StatusOK {
		t.Fatalf("grant status=%d body=%s", rec.Code, rec.Body)
	}
	if rec := do(http.MethodGet, "/api/v1/tenant/grants?resource_type=node", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"resource_id":`+stringID(node.ID)) {
		t.Fatalf("grants=%d %s", rec.Code, rec.Body)
	}
}

func TestTenantQuotaListAllowsFirstConfigurationAndReportsUnconfiguredUsage(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	admin, ok := rig.st.VerifyUser("admin", testPassword)
	if !ok {
		t.Fatal("bootstrap credentials rejected")
	}
	other, err := rig.st.CreateTenant("other-quota", "Other quota", admin.ID, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	const route = "/api/v1/tenant/quotas"
	const holdType = "quota-fixture"
	if err := rig.st.ReserveTenantResourcesPending(1, holdType, 1, map[string]int64{store.QuotaDeployments: 1}); err != nil {
		t.Fatal(err)
	}
	if err := rig.st.ReserveTenantResources(other.ID, holdType, 1, map[string]int64{store.QuotaDeployments: 4}); err != nil {
		t.Fatal(err)
	}
	list := func(session string, limit, reserved, running int64) {
		t.Helper()
		rec := rig.do(session, http.MethodGet, route, "")
		var rows struct {
			Total int                     `json:"total"`
			Items []store.TenantQuotaView `json:"items"`
		}
		err := json.Unmarshal(rec.Body.Bytes(), &rows)
		if rec.Code != http.StatusOK || err != nil || len(rows.Items) == 0 || rows.Total != len(rows.Items) {
			t.Fatalf("quota list returned %d %s", rec.Code, rec.Body)
		}
		found := false
		foundStorage := false
		foundConcurrent := false
		for _, row := range rows.Items {
			if row.Dimension == store.QuotaDeployments {
				found = true
				if row.Limit != limit || row.Reserved != reserved || row.Running != running {
					t.Fatalf("deployment quota = %+v, want limit=%d reserved=%d running=%d", row, limit, reserved, running)
				}
			}
			if row.Dimension == store.QuotaModelStorageBytes {
				foundStorage = true
			}
			if row.Dimension == store.QuotaConcurrentRequest {
				foundConcurrent = true
			}
		}
		if !found || !foundStorage || !foundConcurrent {
			t.Fatalf("quota dimensions missing: deployment=%v model_storage=%v concurrent_requests=%v", found, foundStorage, foundConcurrent)
		}
	}
	list(rig.session, 0, 1, 0)
	for _, invalid := range []string{
		`{"dimension":"deploymets","limit":2}`,
		`{"dimension":"deployments","limit":-1}`,
		`{"dimension":"deployments","limit":2,"tenant_id":2}`,
	} {
		if rec := rig.do(rig.session, http.MethodPut, route, invalid); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid quota update accepted: %d %s", rec.Code, rec.Body)
		}
	}
	if rec := rig.do(rig.session, http.MethodPut, route, `{"dimension":"deployments","limit":3}`); rec.Code != http.StatusOK {
		t.Fatalf("first quota configuration returned %d %s", rec.Code, rec.Body)
	}
	list(rig.session, 3, 1, 0)
	target := localAccountLoginToken(t, rig.do(rig.session, http.MethodPost, "/api/v1/auth/tenant/switch",
		`{"tenant_id":`+stringID(other.ID)+`}`))
	list(target, 0, 0, 4)
}

func TestPlatformTenantManagementCreatesAndSuspendsTenant(t *testing.T) {
	st, err := store.Open("file:tenant_platform_"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	signer, err := auth.NewTokenSigner("tenant-platform-secret", time.Hour)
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
	do := func(method, path, body, action string, target uint) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Aiseed-Access-Reason", "tenant lifecycle test")
		req.Header.Set("X-Correlation-ID", "tenant-management-test")
		req.Header.Set("X-Aiseed-Platform-Capability", platformTestCapability(t, router, token, action, target, "tenant lifecycle test"))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	rec := do(http.MethodPost, "/api/v1/platform/tenants", `{"slug":"research","name":"Research"}`, auth.PlatformTenantCreate, 0)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create tenant status=%d body=%s", rec.Code, rec.Body)
	}
	var created store.Tenant
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.Slug != "research" {
		t.Fatalf("created=%s err=%v", rec.Body, err)
	}
	if rec := do(http.MethodPatch, "/api/v1/platform/tenants/"+stringID(created.ID), `{"status":"suspended"}`, auth.PlatformTenantStatus, created.ID); rec.Code != http.StatusOK {
		t.Fatalf("suspend status=%d body=%s", rec.Code, rec.Body)
	}
	var events []store.AuditEvent
	if err := st.DB().Where("action IN ?", []string{"platform.tenant.create", "platform.tenant.status"}).Order("id asc").Find(&events).Error; err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("platform events=%d, want 2", len(events))
	}
	for _, event := range events {
		if event.TargetTenantID == nil || *event.TargetTenantID != created.ID {
			t.Fatalf("event %q target=%v, want %d", event.Action, event.TargetTenantID, created.ID)
		}
		if event.Reason != "tenant lifecycle test" {
			t.Fatalf("event %q reason=%q", event.Action, event.Reason)
		}
		if event.CorrelationID != "tenant-management-test" {
			t.Fatalf("event %q correlation=%q", event.Action, event.CorrelationID)
		}
		if event.ResultCode != "OK" {
			t.Fatalf("event %q result=%q", event.Action, event.ResultCode)
		}
	}

	before := len(events)
	if rec := do(http.MethodPatch, "/api/v1/platform/tenants/"+stringID(created.ID), `{"status":"invalid"}`, auth.PlatformTenantStatus, created.ID); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid status=%d body=%s", rec.Code, rec.Body)
	}
	if err := st.DB().Where("action IN ?", []string{"platform.tenant.create", "platform.tenant.status"}).Find(&events).Error; err != nil {
		t.Fatal(err)
	}
	if len(events) != before {
		t.Fatalf("failed platform mutation appended success audit: before=%d after=%d", before, len(events))
	}
}

func stringID(id uint) string {
	if id == 0 {
		return "0"
	}
	buf := make([]byte, 0, 10)
	for id > 0 {
		buf = append([]byte{byte('0' + id%10)}, buf...)
		id /= 10
	}
	return string(buf)
}
