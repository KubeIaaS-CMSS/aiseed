package store

import (
	"errors"
	"slices"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
)

func TestNodeGrantActionsAgreeAcrossReadAndPlacementPaths(t *testing.T) {
	st := newTestStore(t)
	tenantID := testTenantID(t, st)
	node, err := st.RegisterNode("grant-action-node", HashToken("grant-action-node"), "node")
	if err != nil {
		t.Fatal(err)
	}
	card := GPU{NodeID: node.ID, Ident: "0", UUID: "grant-action-card"}
	if err := st.db.Create(&card).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	past := now.Add(-time.Hour)
	actions := []string{GrantActionRead, GrantActionUse, GrantActionManage, GrantActionTerminal}
	assertActions := func(grant *TenantResourceGrant, want []string) {
		t.Helper()
		if grant != nil && !slices.Equal(grant.NarrowActions(now), want) {
			t.Fatalf("narrow options %v, want %v", grant.NarrowActions(now), want)
		}
		for _, action := range actions {
			allowed := slices.Contains(want, action)
			if got, err := st.TenantHasResourceAction(tenantID, ResourceTypeNode, node.ID, action, now); err != nil || got != allowed {
				t.Fatalf("point lookup for %s = %v, %v; want %v", action, got, err, allowed)
			}
			if ids, err := st.resourceIDsForTenantAction(tenantID, ResourceTypeNode, action, node.ID); err != nil || (len(ids) == 1) != allowed {
				t.Fatalf("resource projection for %s = %v, %v; want allowed %v", action, ids, err, allowed)
			}
			query, err := st.tenantGPUQuery(tenantID, action)
			if err != nil {
				t.Fatal(err)
			}
			var count int64
			if err := query.Table("gpus AS g").Where("g.id = ?", card.ID).Count(&count).Error; err != nil || (count == 1) != allowed {
				t.Fatalf("GPU lookup for %s count=%d, err=%v; want allowed %v", action, count, err, allowed)
			}
		}
		if nodes, err := st.NodesByUUIDForTenant([]string{node.UUID}, tenantID); err != nil || (len(nodes) == 1) != slices.Contains(want, GrantActionUse) {
			t.Fatalf("placement lookup = %d nodes, %v; want actions %v", len(nodes), err, want)
		}
	}
	for _, tc := range []struct{ raw, effective []string }{
		{actions[:1], actions[:1]}, {actions[1:2], actions[:2]}, {actions[2:3], actions[:3]}, {actions[3:], actions[3:]}, {actions, actions},
	} {
		grant, err := st.GrantTenantResource(tenantID, node.ID, 1, ResourceTypeNode, tc.raw, past, nil)
		if err != nil {
			t.Fatal(err)
		}
		assertActions(grant, tc.effective)
	}
	narrowed, err := st.NarrowTenantResourceGrant(tenantID, node.ID, 1, ResourceTypeNode, []string{GrantActionUse})
	if err != nil {
		t.Fatal(err)
	}
	assertActions(narrowed, actions[:2])
	if err := st.RevokeTenantResource(tenantID, node.ID, ResourceTypeNode); err != nil {
		t.Fatal(err)
	}
	assertActions(nil, nil)
}

func TestPlatformResourceViewsRequireCurrentActionGrants(t *testing.T) {
	st := newTestStore(t)
	tenant := Tenant{Slug: "grant-view", Name: "Grant View", Status: TenantStatusActive}
	if err := st.DB().Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("grant-view-node", HashToken("grant-view-node"), "node")
	if err != nil {
		t.Fatal(err)
	}
	storage, err := st.CreateStorage(&Storage{Name: "grant-view-storage", Type: proto.StorageLocal, Enabled: true, Path: "/models"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	kube, err := st.CreateKubeCluster(KubeCluster{Name: "grant-view-kube"})
	if err != nil {
		t.Fatal(err)
	}
	slurm, err := st.CreateSlurmCluster(SlurmCluster{Name: "grant-view-slurm"})
	if err != nil {
		t.Fatal(err)
	}
	for _, resource := range []struct {
		kind string
		id   uint
		list func(uint) (int, error)
		get  func(uint) error
	}{
		{ResourceTypeNode, node.ID, func(id uint) (int, error) { rows, err := st.FreshFleetNodesForTenant(id); return len(rows), err }, func(id uint) error { _, err := st.NodeWithGPUsForTenant(node.UUID, id, GrantActionRead); return err }},
		{ResourceTypeStorage, storage.ID, func(id uint) (int, error) { rows, err := st.ListStoragesForTenant(id); return len(rows), err }, func(id uint) error { _, err := st.StorageByIDForTenant(storage.ID, id); return err }},
		{ResourceTypeKubeCluster, kube.ID, func(id uint) (int, error) { rows, err := st.KubeClustersForTenant(id); return len(rows), err }, func(id uint) error { _, err := st.KubeClusterByUUIDForTenant(kube.UUID, id); return err }},
		{ResourceTypeSlurmCluster, slurm.ID, func(id uint) (int, error) { rows, err := st.SlurmClustersForTenant(id); return len(rows), err }, func(id uint) error { _, err := st.SlurmClusterByUUIDForTenant(slurm.UUID, id); return err }},
	} {
		t.Run(resource.kind, func(t *testing.T) {
			assertVisible := func(want bool) {
				t.Helper()
				count, err := resource.list(tenant.ID)
				if err != nil || (want && count != 1) || (!want && count != 0) {
					t.Fatalf("visible=%v list count=%d err=%v", want, count, err)
				}
				err = resource.get(tenant.ID)
				if (want && err != nil) || (!want && !errors.Is(err, ErrNotFound)) {
					t.Fatalf("visible=%v get err=%v", want, err)
				}
			}
			if _, err := resource.list(0); !errors.Is(err, ErrTenantContextRequired) {
				t.Fatalf("missing tenant list err=%v", err)
			}
			if err := resource.get(0); !errors.Is(err, ErrTenantContextRequired) {
				t.Fatalf("missing tenant get err=%v", err)
			}
			assertVisible(false)
			now := time.Now().UTC()
			past, future := now.Add(-time.Hour), now.Add(time.Hour)
			for _, grant := range []struct {
				actions []string
				from    time.Time
				until   *time.Time
				visible bool
			}{
				{[]string{GrantActionTerminal}, past, nil, false},
				{[]string{GrantActionRead}, past.Add(-time.Hour), &past, false},
				{[]string{GrantActionRead}, future, nil, false},
				{[]string{GrantActionRead}, past, &future, true},
			} {
				if _, err := st.GrantTenantResource(tenant.ID, resource.id, 1, resource.kind, grant.actions, grant.from, grant.until); err != nil {
					t.Fatal(err)
				}
				assertVisible(grant.visible)
			}
			if err := st.RevokeTenantResource(tenant.ID, resource.id, resource.kind); err != nil {
				t.Fatal(err)
			}
			assertVisible(false)
		})
	}
}

func TestPinnedNodesRejectMissingTenantAndInactiveUseGrants(t *testing.T) {
	st := newTestStore(t)
	tenant, err := ensureDefaultTenant(st.DB())
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("pinned-grant-node", HashToken("pinned-grant-node"), "node")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.NodesByUUIDForTenant([]string{node.UUID}, 0); !errors.Is(err, ErrTenantContextRequired) {
		t.Fatalf("missing tenant err=%v", err)
	}
	now := time.Now().UTC()
	past := now.Add(-time.Hour)
	for _, grant := range []struct {
		from  time.Time
		until *time.Time
		count int
	}{{past.Add(-time.Hour), &past, 0}, {now.Add(time.Hour), nil, 0}, {past, nil, 1}} {
		if _, err := st.GrantTenantResource(tenant.ID, node.ID, 1, ResourceTypeNode, []string{GrantActionUse}, grant.from, grant.until); err != nil {
			t.Fatal(err)
		}
		if rows, err := st.NodesByUUIDForTenant([]string{node.UUID}, tenant.ID); err != nil || len(rows) != grant.count {
			t.Fatalf("pinned count=%d want=%d err=%v", len(rows), grant.count, err)
		}
	}
}
