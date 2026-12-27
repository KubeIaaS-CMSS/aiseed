package api

import (
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/store"
)

// grantImageTestNode registers a node and gives the default tenant a use grant
// on it, the grant a tenant operator needs for per-node image actions.
func grantImageTestNode(t *testing.T, st *store.Store, uuid string) {
	t.Helper()
	if _, err := st.NodeByUUID(uuid); err != nil {
		if _, err := st.RegisterNode(uuid, store.HashToken(uuid), uuid); err != nil {
			t.Fatal(err)
		}
	}
	node, err := st.NodeByUUID(uuid)
	if err != nil {
		t.Fatal(err)
	}
	tenant, err := st.DefaultTenant()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantTenantResource(tenant.ID, node.ID, 0, store.ResourceTypeNode, []string{store.GrantActionUse}, time.Time{}, nil); err != nil {
		t.Fatal(err)
	}
}
