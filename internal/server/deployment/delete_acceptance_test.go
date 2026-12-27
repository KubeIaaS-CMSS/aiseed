package deployment

import (
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
	"context"
	"gorm.io/gorm"
	"testing"
)

func TestBatchDeleteReportsCommittedDeletionWhenControllerReaps(t *testing.T) {
	st, err := store.Open("file:"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dep, err := st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "reaped", State: store.DeployStopped})
	if err != nil {
		t.Fatal(err)
	}
	reaped := false
	err = st.DB().Callback().Update().After("gorm:commit_or_rollback_transaction").Register("test:controller_cleanup", func(tx *gorm.DB) {
		if tx.Error != nil || tx.Statement.Table != "deployments" || reaped {
			return
		}
		fresh, err := st.GetDeployment(dep.ID)
		if err != nil || fresh.State != store.DeployDeleting {
			return
		}
		reaped = true
		if err := st.DeleteDeployment(dep.ID); err != nil {
			t.Fatal(err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	results, err := New(Deps{Store: st, TenantID: testTenantIDContext(st)}).BatchLifecycle(context.Background(), []uint{dep.ID}, ActionDelete, "", nil)
	if !reaped {
		t.Fatal("controller fixture did not reap committed deleting deployment")
	}
	if err != nil || len(results) != 1 || results[0].Status != "succeeded" {
		t.Fatalf("committed deletion reported failed: results=%+v err=%v", results, err)
	}
}
