package store

import (
	"fmt"
	"testing"
)

func createCredentialOwner(t *testing.T, st *Store, id uint) {
	t.Helper()
	user := User{ID: id, Username: fmt.Sprintf("credential-owner-%d", id), Role: "user", LoginStatus: LocalAccountActive}
	if err := st.DB().Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureDefaultMembership(&user); err != nil {
		t.Fatal(err)
	}
}

func testTenantID(t *testing.T, st *Store) uint {
	t.Helper()
	var tenant Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	return tenant.ID
}

// testDeploymentTenant fills the installation tenant into legacy store
// fixtures. Production callers must provide TenantID explicitly; this helper
// only keeps pre-tenant unit fixtures readable while they exercise store
// behavior.
func testDeploymentTenant(t *testing.T, st *Store, d *Deployment) *Deployment {
	if d == nil || d.TenantID != 0 {
		return d
	}
	d.TenantID = testTenantID(t, st)
	return d
}
