package deployment

import (
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
	"context"
	"testing"
)

func TestBatchLifecycleCancellationLeavesRemainingDeploymentsUntouched(t *testing.T) {
	st, err := store.Open("file:"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a, _ := st.CreateDeployment(&store.Deployment{Name: "first", State: store.DeployStopped})
	b, _ := st.CreateDeployment(&store.Deployment{Name: "second", State: store.DeployStopped})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result, err := New(Deps{Store: st}).BatchLifecycle(ctx, []uint{a.ID, b.ID}, ActionStart, "", func(uint, *LifecycleResult) { cancel() })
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
