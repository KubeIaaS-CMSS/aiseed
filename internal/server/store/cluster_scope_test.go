package store

import (
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/bus"
)

func TestClusterScopeFollowsTenantGrant(t *testing.T) {
	st, err := Open("file:"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	first, err := ensureDefaultTenant(st.DB())
	if err != nil {
		t.Fatal(err)
	}
	second := Tenant{Slug: "cluster-scope-second", Name: "Cluster Scope Second", Status: TenantStatusActive}
	if err := st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	kube, err := st.CreateKubeCluster(KubeCluster{Name: "scoped-kube"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantTenantResource(second.ID, kube.ID, 0, ResourceTypeKubeCluster, []string{GrantActionRead}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	if rows, err := st.KubeClustersForTenant(first.ID); err != nil || len(rows) != 0 {
		t.Fatalf("default tenant saw granted cluster: rows=%v err=%v", rows, err)
	}
	if rows, err := st.KubeClustersForTenant(second.ID); err != nil || len(rows) != 1 || rows[0].ID != kube.ID {
		t.Fatalf("granted tenant rows=%v err=%v", rows, err)
	}
}
