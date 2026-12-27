package store

import (
	"aiseed.ai/aiseed/internal/server/bus"
	"errors"
	"testing"
)

func TestCheckDeleteModelDoesNotMutateAndSharesDeleteGuards(t *testing.T) {
	st, err := Open("file:"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	model, err := st.UpsertModel(&Model{Source: "local", SourceID: "/models/one"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CheckDeleteModel(model.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetModel(model.ID); err != nil {
		t.Fatal("preview deleted record")
	}
	dep, err := st.CreateDeployment(&Deployment{TenantID: testTenantID(t, st), Name: "reference", ModelID: model.ID, State: DeployStopped})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CheckDeleteModel(model.ID); !errors.Is(err, ErrReferenced) {
		t.Fatalf("preview %v", err)
	}
	if err := st.DeleteModel(model.ID); !errors.Is(err, ErrReferenced) {
		t.Fatalf("delete %v", err)
	}
	if err := st.DeleteDeployment(dep.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteModel(model.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.CheckDeleteModel(model.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing %v", err)
	}
}
