package deployment

import (
	"context"
	"errors"
	"testing"

	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestCheckLifecycleRejectsConfiguredMissingTenant(t *testing.T) {
	st, err := store.Open("file:"+t.Name()+"_missing_tenant?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dep, err := st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "tenant-required", State: store.DeployStopped})
	if err != nil {
		t.Fatal(err)
	}
	service := New(Deps{Store: st, TenantID: func(context.Context) uint { return 0 }})
	unconfigured := New(Deps{Store: st})
	if _, err := unconfigured.Lifecycle(context.Background(), dep.ID, ActionStart, ""); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Errorf("missing resolver: %v", err)
	}
	if got, err := st.GetDeployment(dep.ID); err != nil || got.State != store.DeployStopped {
		t.Errorf("missing resolver changed deployment: %v, %v", got, err)
	}
	if _, err := unconfigured.modelForTenant(1, 0); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Errorf("model lookup without tenant: %v", err)
	}
	rows := &ListRows{deploymentRows: []store.Deployment{*dep, {ID: dep.ID + 1}}}
	if scoped := rows.ForTenant(0); scoped != nil && len(scoped.deploymentRows) != 0 {
		t.Errorf("missing tenant returned %d deployments", len(scoped.deploymentRows))
	}
	if _, err := service.CheckLifecycle(context.Background(), dep.ID, ActionStart); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Fatalf("missing tenant lifecycle error = %v", err)
	}
}

func TestBatchLifecycleCancellationLeavesRemainingDeploymentsUntouched(t *testing.T) {
	st, err := store.Open("file:"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a, _ := st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "first", State: store.DeployStopped})
	b, _ := st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "second", State: store.DeployStopped})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result, err := New(Deps{Store: st, TenantID: testTenantIDContext(st)}).BatchLifecycle(ctx, []uint{a.ID, b.ID}, ActionStart, "", func(uint, *LifecycleResult) { cancel() })
	if err != nil || len(result) != 2 || result[0].Status != "succeeded" || result[1].Status != "not_executed" {
		t.Fatalf("%+v %v", result, err)
	}
	if dep, _ := st.GetDeployment(b.ID); dep.State != store.DeployStopped {
		t.Fatal("cancelled batch dispatched next item")
	}
	if dep, _ := st.GetDeployment(a.ID); dep.State != store.DeployActive {
		t.Fatal("completed result not persisted")
	}
}

func TestBatchModelPreviewAndDeleteStayInsideActiveTenant(t *testing.T) {
	st, err := store.Open("file:"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	active := testTenantIDContext(st)(context.Background())
	other := store.Tenant{Slug: "other", Name: "Other", Status: store.TenantStatusActive}
	if err := st.DB().Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	foreign, err := st.UpsertModel(&store.Model{TenantID: other.ID, Source: "huggingface", SourceID: "other/secret", Name: "Foreign secret"})
	if err != nil {
		t.Fatal(err)
	}

	service := New(Deps{Store: st, TenantID: func(context.Context) uint { return active }})
	model, err := service.CheckModelRegistrationDeletion(context.Background(), foreign.ID)
	if !errors.Is(err, store.ErrNotFound) || model != nil {
		t.Fatalf("foreign preview model=%+v err=%v", model, err)
	}
	if err := service.DeleteModelRegistration(context.Background(), foreign.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign delete err=%v", err)
	}
	if got, err := st.GetModelForTenant(foreign.ID, other.ID); err != nil || got.Name != "Foreign secret" {
		t.Fatalf("foreign model changed: %+v %v", got, err)
	}
}
