package store

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"aiseed.ai/aiseed/pkg/topoparse"
)

func TestAITenantFleetUsesOnlyGrantedNodesAndDevices(t *testing.T) {
	st := newTestStore(t)
	tenant := Tenant{Slug: "ai-fleet-tenant", Name: "AI Fleet", Status: TenantStatusActive}
	if err := st.DB().Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("ai-fleet-granted", HashToken("one"), "granted")
	if err != nil {
		t.Fatal(err)
	}
	hidden, err := st.RegisterNode("ai-fleet-hidden", HashToken("two"), "hidden")
	if err != nil {
		t.Fatal(err)
	}
	var grantedCard GPU
	for _, n := range []*Node{node, hidden} {
		if err := st.SetNodeState(n.UUID, NodeStateOnline); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 3; i++ {
			card := GPU{NodeID: n.ID, Index: i, Vendor: "nvidia", Name: "H100", MemoryTotal: 80 << 30}
			if err := st.DB().Create(&card).Error; err != nil {
				t.Fatal(err)
			}
			if n.ID == node.ID && i == 2 {
				grantedCard = card
			}
		}
	}
	now := time.Now().UTC()
	if _, err := st.GrantTenantResource(tenant.ID, node.ID, 0, ResourceTypeNode, []string{GrantActionRead}, now, nil); err != nil {
		t.Fatal(err)
	}
	assertCards := func(want int) {
		t.Helper()
		groups, err := st.OnlineGPUGroupsForTenant(tenant.ID)
		if err != nil {
			t.Fatal(err)
		}
		if want == 0 {
			if len(groups) != 0 {
				t.Fatalf("groups=%+v", groups)
			}
			return
		}
		if len(groups) != 1 || groups[0].NodeID != node.ID || groups[0].Cards != want {
			t.Fatalf("groups=%+v want cards=%d", groups, want)
		}
	}
	assertCards(3)
	if _, err := st.GrantTenantResource(tenant.ID, grantedCard.ID, 0, ResourceTypeGPU, []string{GrantActionRead}, now, nil); err != nil {
		t.Fatal(err)
	}
	assertCards(1)
	topo := topoparse.Topology{GPUs: []topoparse.GPU{{Index: 0}, {Index: 1}, {Index: 2}}, Matrix: [][]topoparse.Link{{{Raw: "X"}, {Raw: "NV12"}, {Raw: "SYS"}}, {{Raw: "NV12"}, {Raw: "X"}, {Raw: "PIX"}}, {{Raw: "SYS"}, {Raw: "PIX"}, {Raw: "X"}}}, FastCliques: [][]int{{0, 1, 2}}, NUMAGroups: map[int][]int{0: {0, 1}, 1: {2}}}
	raw, _ := json.Marshal(topo)
	if err := st.DB().Model(&Node{}).Where("id = ?", node.ID).Update("topo_json", string(raw)).Error; err != nil {
		t.Fatal(err)
	}
	projected, err := st.NodeTopologyForTenant(node.UUID, tenant.ID)
	if err != nil || len(projected.GPUs) != 1 || projected.GPUs[0].Index != 2 || len(projected.Matrix) != 1 || len(projected.Matrix[0]) != 1 || projected.Matrix[0][0].Raw != "X" || len(projected.FastCliques) != 1 || len(projected.FastCliques[0]) != 1 || projected.FastCliques[0][0] != 2 || len(projected.NUMAGroups) != 1 || projected.NUMAGroups[1][0] != 2 {
		t.Fatalf("topology=%+v err=%v", projected, err)
	}
	layouts, err := st.NodeCardLayoutsForTenant([]uint{node.ID, hidden.ID}, tenant.ID)
	if err != nil || len(layouts) != 1 || len(layouts[node.ID].Names) != 1 || layouts[node.ID].Names[2] != "H100" || layouts[node.ID].Topology == nil || len(layouts[node.ID].Topology.GPUs) != 1 || layouts[node.ID].Topology.GPUs[0].Index != 2 {
		t.Fatalf("layouts=%+v err=%v", layouts, err)
	}
	if _, err := st.NodeTopologyForTenant(hidden.UUID, tenant.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign topology=%v", err)
	}
	if err := st.RevokeTenantResource(tenant.ID, grantedCard.ID, ResourceTypeGPU); err != nil {
		t.Fatal(err)
	}
	assertCards(0)
	layouts, err = st.NodeCardLayoutsForTenant([]uint{node.ID}, tenant.ID)
	if err != nil || len(layouts) != 0 {
		t.Fatalf("revoked layouts=%+v err=%v", layouts, err)
	}
	if _, err := st.GrantTenantResource(tenant.ID, grantedCard.ID, 0, ResourceTypeGPU, []string{GrantActionRead}, now, nil); err != nil {
		t.Fatal(err)
	}
	assertCards(1)
	past := now.Add(-time.Hour)
	if err := st.DB().Model(&TenantResourceGrant{}).Where("tenant_id = ? AND resource_type = ? AND resource_id = ?", tenant.ID, ResourceTypeNode, node.ID).Update("valid_until", past).Error; err != nil {
		t.Fatal(err)
	}
	assertCards(0)
	if _, err := st.OnlineGPUGroupsForTenant(0); !errors.Is(err, ErrTenantContextRequired) {
		t.Fatalf("unscoped fleet=%v", err)
	}
	if _, err := st.NodeTopologyForTenant(node.UUID, 0); !errors.Is(err, ErrTenantContextRequired) {
		t.Fatalf("unscoped topology=%v", err)
	}
}

func TestAIInstanceReadsDeriveTenantThroughDeployment(t *testing.T) {
	st := newTestStore(t)
	tenant, err := ensureDefaultTenant(st.DB())
	if err != nil {
		t.Fatal(err)
	}
	other := Tenant{Slug: "ai-instance-other", Name: "Other", Status: TenantStatusActive}
	if err := st.DB().Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	a, err := st.CreateDeployment(&Deployment{TenantID: tenant.ID, Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateDeployment(&Deployment{TenantID: other.ID, Name: "b"})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []Instance{{UUID: "ai-instance-own", DeploymentID: a.ID, NodeID: 42}, {UUID: "ai-instance-foreign", DeploymentID: b.ID, NodeID: 42}} {
		if err := st.DB().Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.InstanceByUUIDForTenant("ai-instance-foreign", tenant.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign instance=%v", err)
	}
	if _, err := st.InstanceByUUIDForTenant("ai-instance-own", 0); !errors.Is(err, ErrTenantContextRequired) {
		t.Fatalf("unscoped instance=%v", err)
	}
	own, err := st.InstanceByUUIDForTenant("ai-instance-own", tenant.ID)
	if err != nil || own.DeploymentID != a.ID {
		t.Fatalf("own instance=%+v err=%v", own, err)
	}
	rows, err := st.InstancesForNodeForTenant(42, tenant.ID, 20)
	if err != nil || len(rows) != 1 || rows[0].UUID != "ai-instance-own" {
		t.Fatalf("shared node instances=%+v err=%v", rows, err)
	}
}
