package api

import (
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

func newAcquisitionStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open("file:api_acquisition_"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// saveToRig is a store with one model, a node and an NFS storage whose ready
// state on the node the test sets.
type saveToRig struct {
	st    *store.Store
	h     *apiHandlers
	node  *store.Node
	model *store.Model
	nfs   *store.Storage
}

func newSaveToRig(t *testing.T) *saveToRig {
	t.Helper()
	st := newAcquisitionStore(t)
	node, err := st.RegisterNode("gpu-a", store.HashToken("a"), "gpu-a")
	if err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&store.Model{TenantID: 1, Source: "huggingface", SourceID: "org/model", Revision: "main"})
	if err != nil {
		t.Fatal(err)
	}
	grantTestNode(t, st, node)
	nfs, err := st.CreateStorage(&store.Storage{Name: "team-nfs", Type: proto.StorageNFS, Enabled: true, AllNodes: true,
		Path: "/mnt/aiseed/team-nfs", Export: "nfs.example.internal:/export/team"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	grantStorageTestResource(t, st, store.ResourceTypeStorage, nfs.ID, store.GrantActionRead, store.GrantActionUse, store.GrantActionManage)
	return &saveToRig{st: st, node: node, model: model, nfs: nfs,
		h: &apiHandlers{d: Deps{Store: st, Online: func(string) bool { return true }}}}
}

func (r *saveToRig) nfsState(t *testing.T, state string, writable bool) {
	t.Helper()
	if err := r.st.ApplyStorageStatus(r.node.ID, proto.StorageStatusReport{Storages: []proto.StorageStatus{
		{ID: r.nfs.ID, State: state, Path: "/mnt/aiseed/team-nfs", Writable: writable},
	}}); err != nil {
		t.Fatal(err)
	}
}
