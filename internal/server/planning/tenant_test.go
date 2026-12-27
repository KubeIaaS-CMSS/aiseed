package planning

import (
	"testing"

	"aiseed.ai/aiseed/internal/server/store"
)

// planningTestTenant keeps planning fixtures explicit about ownership. The
// production store deliberately rejects zero-tenant deployments; tests that
// exercise the shared scheduling ledger still need a concrete tenant row.
func planningTestTenant(t testing.TB, st *store.Store) uint {
	t.Helper()
	var tenant store.Tenant
	if err := st.DB().Where("slug = ?", "default").First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	return tenant.ID
}

func planningTenantize(t testing.TB, st *store.Store, dep *store.Deployment) *store.Deployment {
	t.Helper()
	if dep.TenantID == 0 {
		dep.TenantID = planningTestTenant(t, st)
	}
	return dep
}
