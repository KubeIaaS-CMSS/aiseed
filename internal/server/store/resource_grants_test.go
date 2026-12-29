package store

import (
	"errors"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
)

func TestApplyTenantGPUGrantsRejectsMissingTenantContext(t *testing.T) {
	st := newTestStore(t)
	if err := st.applyTenantGPUGrants([]Node{{ID: 1}}, 0, GrantActionRead); !errors.Is(err, ErrTenantContextRequired) {
		t.Fatalf("missing tenant grant projection error = %v", err)
	}
}

func TestTenantGrantActionsUseTypedColumnsAndClearReplacedPermissions(t *testing.T) {
	st := newTestStore(t)
	var tenant Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"action_read", "action_use", "action_manage", "action_terminal"} {
		if !st.DB().Migrator().HasColumn(&TenantResourceGrant{}, column) {
			t.Fatalf("missing typed permission column %s", column)
		}
	}
	if st.DB().Migrator().HasColumn(&TenantResourceGrant{}, "actions") {
		t.Fatal("grant schema retained an opaque action list")
	}
	now := time.Now().UTC()
	first, err := st.GrantTenantResource(tenant.ID, 42, 1, ResourceTypeNode, []string{GrantActionUse, GrantActionManage, GrantActionTerminal}, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.GrantTenantResource(tenant.ID, 42, 1, ResourceTypeNode, []string{GrantActionRead}, now, nil)
	if err != nil || first.ID != second.ID || second.Version != first.Version+1 {
		t.Fatalf("replace grant=%+v err=%v", second, err)
	}
	var saved TenantResourceGrant
	if err := st.DB().First(&saved, second.ID).Error; err != nil {
		t.Fatal(err)
	}
	if saved.Actions != (ResourceGrantActions{Read: true}) {
		t.Fatalf("replacement kept old permissions: %+v", saved.Actions)
	}
	for _, action := range []string{GrantActionUse, GrantActionManage, GrantActionTerminal, "unknown"} {
		if allowed, err := st.TenantHasResourceAction(tenant.ID, ResourceTypeNode, 42, action, now); err != nil || allowed {
			t.Errorf("replaced permission still allowed: action=%s allowed=%v err=%v", action, allowed, err)
		}
	}
}

func TestTenantResourceGrantLifecycleAndExpiry(t *testing.T) {
	st := newTestStore(t)
	var tenant Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	grant, err := st.GrantTenantResource(tenant.ID, 7, 1, ResourceTypeNode, []string{GrantActionUse, GrantActionTerminal, GrantActionUse}, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if grant.Version != 1 || !grantHasAction(grant.Actions, GrantActionUse) {
		t.Fatalf("grant=%+v", grant)
	}
	if ok, err := st.TenantHasResourceAction(tenant.ID, ResourceTypeNode, 7, GrantActionUse, now.Add(time.Second)); err != nil || !ok {
		t.Fatalf("use action ok=%v err=%v", ok, err)
	}
	if ok, err := st.TenantHasResourceAction(tenant.ID, ResourceTypeNode, 7, GrantActionManage, now.Add(time.Second)); err != nil || ok {
		t.Fatalf("manage action ok=%v err=%v", ok, err)
	}
	if _, err := st.GrantTenantResource(tenant.ID, 7, 2, ResourceTypeNode, []string{GrantActionRead}, now, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := st.ListTenantResourceGrants(tenant.ID, ResourceTypeNode)
	if err != nil || len(rows) != 1 || rows[0].Version != 2 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	if err := st.RevokeTenantResource(tenant.ID, 7, ResourceTypeNode); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.TenantHasResourceAction(tenant.ID, ResourceTypeNode, 7, GrantActionRead, now.Add(time.Second)); err != nil || ok {
		t.Fatalf("revoked action ok=%v err=%v", ok, err)
	}
}

func TestRevokingNodeGrantMarksDeploymentForControlledDrain(t *testing.T) {
	st := newTestStore(t)
	tenantID := testTenantID(t, st)
	node, err := st.RegisterNode("drain-node", HashToken("drain-node-token"), "drain-node-token")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(&Deployment{TenantID: tenantID, NodeID: node.ID, Name: "drain", ServedName: "drain", State: DeployActive, Replicas: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantTenantResource(tenantID, node.ID, 1, ResourceTypeNode, []string{GrantActionUse}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	if err := st.RevokeTenantResource(tenantID, node.ID, ResourceTypeNode); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetDeployment(dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ExpansionBlocked || got.ExpansionBlockReason == "" {
		t.Fatalf("deployment was not placed into controlled drain: %+v", got)
	}
	if err := st.ScaleDeploymentReplicas(dep.ID, 1, 2, nil); !errors.Is(err, ErrDeploymentExpansionBlocked) {
		t.Fatalf("scale after grant revocation err=%v", err)
	}
	if err := st.ResumeDeploymentScheduling(t.Context(), tenantID, dep.ID, AuditEvent{
		ActorUserID: 1, ActorTenantID: tenantID, PrincipalKind: "platform_capability",
		Reason: "verify resumed grant", CorrelationID: "resume-grant-test",
	}, func(*Store, *Deployment) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := st.ScaleDeploymentReplicas(dep.ID, 1, 2, nil); err != nil {
		t.Fatalf("scale after explicit drain clear: %v", err)
	}
}

func TestTenantResourceGrantDoesNotCrossTenants(t *testing.T) {
	st := newTestStore(t)
	var first Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&first).Error; err != nil {
		t.Fatal(err)
	}
	second := Tenant{Slug: "grant-second", Name: "Second", Status: TenantStatusActive}
	if err := st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantTenantResource(first.ID, 9, 1, ResourceTypeGPU, []string{GrantActionUse}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.TenantHasResourceAction(second.ID, ResourceTypeGPU, 9, GrantActionUse, time.Now().UTC()); err != nil || ok {
		t.Fatalf("cross-tenant grant ok=%v err=%v", ok, err)
	}
}

func TestFreshFleetNodesForTenantUsesNodeGrants(t *testing.T) {
	st := newTestStore(t)
	var tenant Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	second := Tenant{Slug: "nodes-second", Name: "Second", Status: TenantStatusActive}
	if err := st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	_, err := st.RegisterNode("grant-node-one", HashToken("one"), "one")
	if err != nil {
		t.Fatal(err)
	}
	two, err := st.RegisterNode("grant-node-two", HashToken("two"), "two")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantTenantResource(second.ID, two.ID, 1, ResourceTypeNode, []string{GrantActionRead}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	rows, err := st.FreshFleetNodesForTenant(second.ID)
	if err != nil || len(rows) != 1 || rows[0].ID != two.ID {
		t.Fatalf("second nodes=%+v err=%v", rows, err)
	}
	rows, err = st.FreshFleetNodesForTenant(tenant.ID)
	if err != nil || len(rows) != 0 {
		t.Fatalf("default nodes=%+v err=%v", rows, err)
	}
}

func TestFreshFleetNodesForTenantActionSeparatesReadFromUse(t *testing.T) {
	st := newTestStore(t)
	second := Tenant{Slug: "nodes-action-second", Name: "Second", Status: TenantStatusActive}
	if err := st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("grant-action-node", HashToken("grant-action"), "grant-action")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantTenantResource(second.ID, node.ID, 1, ResourceTypeNode, []string{GrantActionRead}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	rows, err := st.FreshFleetNodesForTenantAction(second.ID, GrantActionUse)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("read-only grant entered scheduling candidates: %+v", rows)
	}
	rows, err = st.FreshFleetNodesForTenantAction(second.ID, GrantActionRead)
	if err != nil || len(rows) != 1 || rows[0].ID != node.ID {
		t.Fatalf("read grant projection=%+v err=%v", rows, err)
	}
}

func TestTenantGPUGrantNarrowsNodeCardsAndRevokeRemovesThem(t *testing.T) {
	st := newTestStore(t)
	second := Tenant{Slug: "gpu-scope-second", Name: "GPU Scope", Status: TenantStatusActive}
	if err := st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("gpu-scope-node", HashToken("gpu-scope"), "gpu-scope")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateNodeStatus(node.UUID, proto.NodeStatus{Sys: proto.SysInfo{Hostname: node.UUID, GPUVendor: "nvidia"}, GPUs: []proto.GPUInfo{
		{Index: 0, UUID: "GPU-scope-0", Name: "H100", Vendor: "nvidia", MemoryTotalBytes: 80 << 30, Healthy: true},
		{Index: 1, UUID: "GPU-scope-1", Name: "H100", Vendor: "nvidia", MemoryTotalBytes: 80 << 30, Healthy: true},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantTenantResource(second.ID, node.ID, 1, ResourceTypeNode, []string{GrantActionRead, GrantActionUse}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	withCards, err := st.NodeWithGPUsForTenant(node.UUID, second.ID, GrantActionUse)
	if err != nil || len(withCards.OwnedGPUs()) != 2 {
		t.Fatalf("baseline cards=%+v err=%v", withCards, err)
	}
	var cards []GPU
	if err := st.DB().Where("node_id = ?", node.ID).Order("id").Find(&cards).Error; err != nil || len(cards) != 2 {
		t.Fatalf("cards=%+v err=%v", cards, err)
	}
	if _, err := st.GrantTenantResource(second.ID, cards[0].ID, 1, ResourceTypeGPU, []string{GrantActionUse}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	withCards, err = st.NodeWithGPUsForTenant(node.UUID, second.ID, GrantActionUse)
	if err != nil || len(withCards.OwnedGPUs()) != 1 || withCards.OwnedGPUs()[0].Index != 0 || withCards.GPUCount != 1 {
		t.Fatalf("narrowed cards=%+v err=%v", withCards, err)
	}
	if err := st.RevokeTenantResource(second.ID, cards[0].ID, ResourceTypeGPU); err != nil {
		t.Fatal(err)
	}
	withCards, err = st.NodeWithGPUsForTenant(node.UUID, second.ID, GrantActionUse)
	if err != nil || len(withCards.OwnedGPUs()) != 0 {
		t.Fatalf("revoked card projection=%+v err=%v", withCards, err)
	}
}

func TestStorageGrantScopesVisibility(t *testing.T) {
	st := newTestStore(t)
	var first Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&first).Error; err != nil {
		t.Fatal(err)
	}
	second := Tenant{Slug: "storage-second", Name: "Second", Status: TenantStatusActive}
	if err := st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	row, err := st.CreateStorage(&Storage{Name: "shared-storage", Type: proto.StorageLocal, Enabled: true, Path: "/models"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.StorageByIDForTenant(row.ID, second.ID); err != ErrNotFound {
		t.Fatalf("ungranted storage read=%v, want not found", err)
	}
	if _, err := st.GrantTenantResource(second.ID, row.ID, 1, ResourceTypeStorage, []string{GrantActionRead, GrantActionUse}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	if got, err := st.StorageByIDForTenant(row.ID, second.ID); err != nil || got.ID != row.ID {
		t.Fatalf("granted storage=%+v err=%v", got, err)
	}
}
