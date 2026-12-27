package api

import (
	"context"
	"errors"
	"testing"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/deployment"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestTenantDeploymentListRejectsMissingScopeAndUnassignedRows(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	var primary store.Tenant
	if err := rig.st.DB().Where("slug = ?", "default").First(&primary).Error; err != nil {
		t.Fatal(err)
	}
	other := store.Tenant{Slug: "list-other", Name: "Other", Status: store.TenantStatusActive}
	if err := rig.st.DB().Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	var ownID, ownInstanceID uint
	for i, tenantID := range []uint{0, primary.ID, other.ID} {
		// Raw writes deliberately include invalid ownerless rows: neither the
		// default tenant nor a missing principal may adopt them on read.
		dep := store.Deployment{TenantID: tenantID, Name: "private-service"}
		if err := rig.st.DB().Create(&dep).Error; err != nil {
			t.Fatal(err)
		}
		inst := store.Instance{DeploymentID: dep.ID, UUID: []string{"unassigned-instance", "own-instance", "foreign-instance"}[i]}
		if err := rig.st.DB().Create(&inst).Error; err != nil {
			t.Fatal(err)
		}
		if tenantID == primary.ID {
			ownID, ownInstanceID = dep.ID, inst.ID
		}
	}
	for _, cached := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "snapshot"}[cached], func(t *testing.T) {
			h := &apiHandlers{d: Deps{Store: rig.st}}
			if cached {
				h.d.Lists = deployment.NewLists(rig.st, nil, nil)
			}
			rows, deps, insts, err := h.listRowsForContext(context.Background())
			if !errors.Is(err, store.ErrTenantContextRequired) || rows != nil || deps != nil || insts != nil {
				t.Fatalf("missing scope admitted: rows=%v deps=%v instances=%v err=%v", rows != nil, deps, insts, err)
			}
			ctx := auth.WithPrincipal(context.Background(), auth.Principal{TenantID: primary.ID})
			rows, deps, insts, err = h.listRowsForContext(ctx)
			if err != nil || rows == nil || len(deps) != 1 || deps[0].ID != ownID || len(insts) != 1 || insts[0].ID != ownInstanceID {
				t.Fatalf("tenant projection: rows=%v deps=%v instances=%v err=%v", rows != nil, deps, insts, err)
			}
			// Reading another tenant must not poison the shared snapshot.
			otherCtx := auth.WithPrincipal(context.Background(), auth.Principal{TenantID: other.ID})
			_, foreign, _, err := h.listRowsForContext(otherCtx)
			if err != nil || len(foreign) != 1 || foreign[0].TenantID != other.ID {
				t.Fatalf("other tenant projection: deps=%v err=%v", foreign, err)
			}
			_, deps, _, err = h.listRowsForContext(ctx)
			if err != nil || len(deps) != 1 || deps[0].ID != ownID {
				t.Fatalf("snapshot contaminated after tenant switch: deps=%v err=%v", deps, err)
			}
		})
	}
}
