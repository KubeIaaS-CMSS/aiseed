package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/store"
)

// A platform token bound to a tenant carries that membership's tenant role,
// so tenantRole must consult the token's scope as well as the role: a read
// token for a tenant_admin may read tenant management views but never write
// them.
func TestTenantRoleWriteRoutesRefuseReadScopePlatformTokens(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	admin, err := rig.st.AuthenticateUser("admin", "aiseed-test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	var membership store.TenantMembership
	if err := rig.st.DB().Where("user_id = ?", admin.ID).First(&membership).Error; err != nil {
		t.Fatal(err)
	}
	if membership.Role != store.TenantRoleAdmin || membership.TenantID == 0 {
		t.Fatalf("default admin membership = %+v, want an active tenant_admin", membership)
	}
	read := rig.mint("read")
	write := rig.mint("write")

	quotaBody := fmt.Sprintf(`{"dimension":%q,"limit":7}`, store.QuotaDeployments)
	for _, tc := range []struct {
		name, method, path, body string
	}{
		{"quotas", http.MethodPut, "/api/v1/tenant/quotas", quotaBody},
		{"grants", http.MethodPut, "/api/v1/tenant/grants", `{"resource_type":"node","resource_id":1,"actions":["read"]}`},
		{"member role", http.MethodPatch, fmt.Sprintf("/api/v1/tenant/members/%d", admin.ID), `{"role":"tenant_viewer"}`},
		{"grant delete", http.MethodDelete, "/api/v1/tenant/grants/1", ""},
		{"image sync", http.MethodPost, "/api/v1/images/1/nodes/node-1/sync", "{}"},
		{"image cancel", http.MethodPost, "/api/v1/images/1/nodes/node-1/cancel", "{}"},
		{"image remove", http.MethodDelete, "/api/v1/images/1/nodes/node-1", ""},
		{"catalog template", http.MethodPost, "/api/v1/deployments/1/catalog-template", "{}"},
	} {
		rec := rig.do(read, tc.method, tc.path, tc.body)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"code":"PLATFORM_TOKEN_READ_ONLY"`) {
			t.Fatalf("read token %s: got %d %s, want 403 PLATFORM_TOKEN_READ_ONLY", tc.name, rec.Code, rec.Body)
		}
	}

	// A write token with the same membership role still performs the write.
	if rec := rig.do(write, http.MethodPut, "/api/v1/tenant/quotas", quotaBody); rec.Code != http.StatusOK {
		t.Fatalf("write token quota update: %d %s", rec.Code, rec.Body)
	}
	var policy store.TenantQuotaPolicy
	if err := rig.st.DB().Where("tenant_id = ? AND dimension = ?", membership.TenantID, store.QuotaDeployments).First(&policy).Error; err != nil || policy.Limit != 7 {
		t.Fatalf("write token did not persist the quota: policy=%+v err=%v", policy, err)
	}

	// Reads stay available to the read token.
	if rec := rig.do(read, http.MethodGet, "/api/v1/tenant/quotas", ""); rec.Code != http.StatusOK {
		t.Fatalf("read token quota read: %d %s", rec.Code, rec.Body)
	}
}
