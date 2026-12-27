package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestTenantSharedModelDeleteRequiresManageAndRejectsOverlappingPaths(t *testing.T) {
	rig := newTenantRouteRoleRig(t)
	operator := rig.token(t, auth.TenantRoleOperator)
	viewer := rig.token(t, auth.TenantRoleViewer)
	st := rig.st
	other, err := st.CreateTenant("storage-delete-other", "Another tenant", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	storage, err := st.CreateStorage(&store.Storage{Name: "shared-model-delete", Type: proto.StorageNFS, Enabled: true, AllNodes: true,
		Path: "/mnt/shared-model-delete", Export: "nfs.example.internal:/shared-model-delete"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("shared-model-writer", "test-hash", "Shared model writer")
	if err != nil {
		t.Fatal(err)
	}
	grantTestNode(t, st, node)
	if err := st.ApplyStorageStatus(node.ID, proto.StorageStatusReport{Storages: []proto.StorageStatus{
		{ID: storage.ID, State: proto.StorageStateReady, Path: storage.Path, Writable: true},
	}}); err != nil {
		t.Fatal(err)
	}
	var calls []string
	var aliasTarget store.FileRef
	var deletionID string
	var lostReceipt bool
	rig.h = Router(Deps{Store: st, AuthSigner: rig.signer, Online: func(uuid string) bool { return uuid == node.UUID },
		CallNode: func(_ context.Context, uuid, method string, body any) (json.RawMessage, error) {
			calls = append(calls, method)
			if uuid != node.UUID {
				return nil, fmt.Errorf("unexpected writer %s", uuid)
			}
			switch method {
			case proto.RPCStoragePeers:
				return json.RawMessage(`{"peers":[]}`), nil
			case proto.RPCStorageDirectoryRemove:
				params, ok := body.(proto.DirectoryRemoveParams)
				if !ok || params.StorageID != storage.ID || params.RelPath != "models/independent" ||
					params.Path != storage.Path+"/models/independent" || params.DeletionID == "" {
					break
				}
				if _, err := st.RegisterModelFile(aliasTarget, "independent/future", 20); !errors.Is(err, store.ErrCacheDeletionPending) {
					t.Errorf("overlapping registration entered while agent removed the managed model: %v", err)
				}
				if !lostReceipt {
					lostReceipt = true
					deletionID = params.DeletionID
					return nil, context.DeadlineExceeded
				}
				if params.DeletionID != deletionID {
					t.Errorf("retried deletion changed operation ID: %q != %q", params.DeletionID, deletionID)
				}
				return json.Marshal(proto.DirectoryRemoveResult{DeletionID: params.DeletionID, StorageID: params.StorageID,
					RelPath: params.RelPath, Path: params.Path, Removed: true})
			}
			return nil, fmt.Errorf("unexpected operation %s: %+v", method, body)
		}})
	makeModel := func(tenant, storageID uint, name, path string) uint {
		t.Helper()
		model, err := st.UpsertModel(&store.Model{TenantID: tenant, Source: "huggingface", SourceID: "registry/" + name, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.UpsertModelFile(&store.ModelFile{ModelID: model.ID, StorageID: storageID, Path: path, State: proto.MFPresent}); err != nil {
			t.Fatal(err)
		}
		return model.ID
	}
	owned := makeModel(1, storage.ID, "owned", "models/tree")
	foreign := makeModel(other.ID, storage.ID, "foreign", "models/tree/nested")
	alias, err := st.CreateStorage(&store.Storage{Name: "shared-model-delete-alias", Type: proto.StorageNFS, Enabled: true, AllNodes: true,
		Path: "/mnt/shared-model-alias", Export: "nfs.example.internal:/shared-model-delete/models"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	aliasOwner := makeModel(1, storage.ID, "alias-owner", "models/shared")
	aliasForeign := makeModel(other.ID, alias.ID, "alias-foreign", "shared/subdir")
	path := func(id uint) string { return fmt.Sprintf("/api/v1/models/%d/storages/%d", id, storage.ID) }
	grant := func(action string) {
		t.Helper()
		if _, err := st.GrantTenantResource(1, storage.ID, 0, store.ResourceTypeStorage, []string{action}, time.Now().UTC(), nil); err != nil {
			t.Fatal(err)
		}
	}
	grant(store.GrantActionUse)
	if got := rig.do(t, operator, http.MethodDelete, path(owned), ""); got != http.StatusNotFound {
		t.Fatalf("operator without manage grant = %d", got)
	}
	grant(store.GrantActionManage)
	if got := rig.do(t, viewer, http.MethodDelete, path(owned), ""); got != http.StatusForbidden {
		t.Fatalf("viewer with manage grant = %d", got)
	}
	if got := rig.do(t, operator, http.MethodDelete, path(foreign), ""); got != http.StatusNotFound {
		t.Fatalf("foreign model = %d", got)
	}
	req := httptest.NewRequest(http.MethodDelete, path(owned), nil)
	req.Header.Set("Authorization", "Bearer "+operator)
	rec := httptest.NewRecorder()
	rig.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "MODEL_DIRECTORY_CHANGED") || strings.Contains(rec.Body.String(), "nested") {
		t.Fatalf("overlapping path response: %d %s", rec.Code, rec.Body)
	}
	for _, id := range []uint{owned, foreign} {
		if _, err := st.ModelFileAt(store.FileRef{ModelID: id, StorageID: storage.ID}); err != nil {
			t.Fatalf("refused delete changed model %d: %v", id, err)
		}
	}
	if got := rig.do(t, operator, http.MethodDelete, path(aliasOwner), ""); got != http.StatusConflict {
		t.Fatalf("nested export containing another tenant's file: %d", got)
	}
	if _, err := st.ModelFileAt(store.FileRef{ModelID: aliasForeign, StorageID: alias.ID}); err != nil {
		t.Fatalf("refused alias delete changed the other tenant's file: %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("refused deletes called the node: %v", calls)
	}
	independent := makeModel(1, storage.ID, "independent", "models/independent")
	future, err := st.UpsertModel(&store.Model{TenantID: other.ID, Source: "local", SourceID: "future", Name: "future"})
	if err != nil {
		t.Fatal(err)
	}
	aliasTarget = store.FileRef{ModelID: future.ID, StorageID: alias.ID}
	if got := rig.do(t, operator, http.MethodDelete, path(independent), ""); got != http.StatusConflict || !lostReceipt {
		t.Fatalf("lost receipt = %d (calls %v)", got, calls)
	}
	pending, err := st.PendingDirectoryDeletions()
	if err != nil || len(pending) != 1 || pending[0].TransferID != deletionID {
		t.Fatalf("managed deletion is not recoverable: %+v %v", pending, err)
	}
	if _, err := st.RegisterModelFile(aliasTarget, "independent/future", 20); !errors.Is(err, store.ErrCacheDeletionPending) {
		t.Fatalf("lost receipt cleared the deletion fence: %v", err)
	}
	if got := rig.do(t, operator, http.MethodDelete, path(independent), ""); got != http.StatusOK {
		t.Fatalf("operator deleting an independently owned directory = %d (calls %v)", got, calls)
	}
	if len(calls) != 3 || calls[0] != proto.RPCStoragePeers || calls[1] != proto.RPCStorageDirectoryRemove || calls[2] != proto.RPCStorageDirectoryRemove {
		t.Fatalf("independent deletion RPCs = %v", calls)
	}
	if _, err := st.ModelFileAt(store.FileRef{ModelID: independent, StorageID: storage.ID}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("successful delete left model file registered: %v", err)
	}
	if _, err := st.RegisterModelFile(aliasTarget, "independent/future", 20); err != nil {
		t.Fatalf("confirmed deletion still fences the path: %v", err)
	}
}

// An instance on an nfs_cache storage reads its node's cache entry, not the
// authoritative copy: deleting the model from the storage must see that
// reader, and must not touch any file while it is refused.
func TestDeletingAModelFromACacheStorageSeesTheCacheReaders(t *testing.T) {
	st, err := store.Open("file:"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node, err := st.RegisterNode("gpu3", store.HashToken("t"), "gpu3")
	if err != nil {
		t.Fatal(err)
	}
	cache, err := st.CreateStorage(&store.Storage{Name: "lab-nfs", Type: proto.StorageNFSCache, Enabled: true, AllNodes: true,
		Path: "/mnt/aiseed/lab-nfs", Export: "nfs.example.internal:/export/lab"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	grantTestNode(t, st, node)
	grantStorageTestResource(t, st, store.ResourceTypeStorage, cache.ID, store.GrantActionRead, store.GrantActionUse, store.GrantActionManage)
	if err := st.ApplyStorageStatus(node.ID, proto.StorageStatusReport{Storages: []proto.StorageStatus{
		{ID: cache.ID, State: proto.StorageStateReady, Path: "/mnt/aiseed/lab-nfs", Writable: true, CachePath: "/opt/aiseed/cache/lab-nfs"},
	}}); err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&store.Model{Source: "modelscope", SourceID: "Qwen/Qwen2.5-0.5B-Instruct", Name: "q05"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertModelFile(&store.ModelFile{ModelID: model.ID, StorageID: cache.ID, Path: "Qwen/Qwen2.5-0.5B-Instruct", State: proto.MFPresent}); err != nil {
		t.Fatal(err)
	}
	cached, err := st.UpsertModelFile(&store.ModelFile{ModelID: model.ID, StorageID: cache.ID, NodeID: node.ID, Path: "/opt/aiseed/cache/lab-nfs/q05", State: proto.MFPresent})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "q05", ServedName: "q05", ModelID: model.ID, State: store.DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateInstances([]*store.Instance{{UUID: "q05-0", DeploymentID: dep.ID, NodeID: node.ID, State: proto.InstRunning}},
		[][]store.InstanceModelFile{{{ModelID: model.ID, ModelFileID: cached.ID, HostPath: cached.Path}}}); err != nil {
		t.Fatal(err)
	}
	var calls []string
	h := &apiHandlers{d: Deps{Store: st, Online: func(string) bool { return true },
		CallNode: func(_ context.Context, _ string, method string, _ any) (json.RawMessage, error) {
			calls = append(calls, method)
			return json.RawMessage(`{}`), nil
		}}}
	del := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, "/", nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", fmt.Sprint(model.ID))
		rctx.URLParams.Add("storage_id", fmt.Sprint(cache.ID))
		req = req.WithContext(auth.WithPrincipal(context.WithValue(req.Context(), chi.RouteCtxKey, rctx), auth.Principal{TenantID: 1}))
		rec := httptest.NewRecorder()
		h.deleteModelInStorage(rec, req)
		return rec
	}
	rec := del()
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), fmt.Sprintf(`"deployment_ids":[%d]`, dep.ID)) {
		t.Fatalf("delete while a cache is read = %d %s", rec.Code, rec.Body.String())
	}
	if len(calls) != 0 {
		t.Fatalf("a refused delete called the node: %v", calls)
	}
	if row, err := st.ModelFileByID(cached.ID); err != nil || row.State != proto.MFPresent {
		t.Fatalf("cache row after a refused delete = %+v err=%v", row, err)
	}
}

// A second storage with a name already in use is a conflict the form can
// say, not an internal error; a refused storage delete leaves this control
// plane's heartbeat in place for the others to see.
func TestStorageNameConflictAndRefusedDeleteKeepTheHeartbeat(t *testing.T) {
	st, err := store.Open("file:"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node, err := st.RegisterNode("gpu3", store.HashToken("t"), "gpu3")
	if err != nil {
		t.Fatal(err)
	}
	nfs, err := st.CreateStorage(&store.Storage{Name: "team-nfs", Type: proto.StorageNFS, Enabled: true, AllNodes: true,
		Path: "/mnt/aiseed/team-nfs", Export: "nfs.example.internal:/export/team"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	grantTestNode(t, st, node)
	grantStorageTestResource(t, st, store.ResourceTypeStorage, nfs.ID, store.GrantActionRead, store.GrantActionUse, store.GrantActionManage)
	if err := st.ApplyStorageStatus(node.ID, proto.StorageStatusReport{Storages: []proto.StorageStatus{
		{ID: nfs.ID, State: proto.StorageStateReady, Path: "/mnt/aiseed/team-nfs", Writable: true},
	}}); err != nil {
		t.Fatal(err)
	}
	var calls []string
	h := &apiHandlers{d: Deps{Store: st, Online: func(string) bool { return true },
		CallNode: func(_ context.Context, _ string, method string, _ any) (json.RawMessage, error) {
			calls = append(calls, method)
			return json.RawMessage(`{"peers":[]}`), nil
		}}}

	if _, err := st.CreateStorage(&store.Storage{Name: "team-nfs", Type: proto.StorageLocal, Enabled: true, AllNodes: true, Path: "/data"}, nil); !errors.Is(err, store.ErrStorageNameTaken) {
		t.Fatalf("duplicate name = %v", err)
	}
	rec := httptest.NewRecorder()
	writeStoreErr(rec, fmt.Errorf("wrapped: %w", store.ErrStorageNameTaken))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"`+ErrorStorageNameTaken+`"`) {
		t.Fatalf("duplicate name response = %d %s", rec.Code, rec.Body.String())
	}

	if _, err := st.CreateDeploymentWithRequirements(&store.Deployment{TenantID: 1, Name: "d", ServedName: "d"},
		map[string][]string{"aiseed.ai/storage": {fmt.Sprint(nfs.ID)}}); err != nil {
		t.Fatal(err)
	}
	del := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, "/", nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", fmt.Sprint(nfs.ID))
		req = req.WithContext(auth.WithPrincipal(context.WithValue(req.Context(), chi.RouteCtxKey, rctx), auth.Principal{TenantID: 1}))
		rec := httptest.NewRecorder()
		h.deleteStorage(rec, req)
		return rec
	}
	if rec := del(); rec.Code != http.StatusConflict {
		t.Fatalf("delete a storage a deployment is limited to = %d %s", rec.Code, rec.Body.String())
	}
	if len(calls) != 0 {
		t.Fatalf("a refused delete withdrew the heartbeat: %v", calls)
	}
	if err := st.DB().Where("1 = 1").Delete(&store.DeploymentNodeRequirement{}).Error; err != nil {
		t.Fatal(err)
	}
	if rec := del(); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
	if len(calls) != 1 || calls[0] != proto.RPCStoragePeers {
		t.Fatalf("calls after the delete = %v, want the heartbeat withdrawn once", calls)
	}
}

// The storage form shows the default directories the server applies, and a
// trial mount of a shared storage without a path is tried where a create
// would mount it.
func TestStorageDefaultsComeFromTheServer(t *testing.T) {
	st, err := store.Open("file:"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node, err := st.RegisterNode("gpu3", store.HashToken("t"), "gpu3")
	if err != nil {
		t.Fatal(err)
	}
	grantTestNode(t, st, node)
	var probed proto.StorageProbeParams
	h := &apiHandlers{d: Deps{Store: st, Online: func(string) bool { return true },
		CallNode: func(_ context.Context, _ string, method string, params any) (json.RawMessage, error) {
			if method == proto.RPCStorageProbe {
				probed = params.(proto.StorageProbeParams)
			}
			return json.RawMessage(`{"ok":true,"readable":true,"writable":true}`), nil
		}}}
	rec := httptest.NewRecorder()
	h.getStorageSettings(rec, tenantHTTPRequest(http.MethodGet, "/", nil))
	if !strings.Contains(rec.Body.String(), `"defaults":{"local_path":"/opt/aiseed/models","mount_root":"/mnt/aiseed","cache_root":"/opt/aiseed/cache"}`) {
		t.Fatalf("settings = %s", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.probeStorage(rec, tenantHTTPRequest(http.MethodPost, "/", strings.NewReader(
		`{"node_uuid":"`+node.UUID+`","type":"nfs","name":"lab-nfs","export":"nfs.example.internal:/export/lab"}`)))
	if rec.Code != http.StatusOK || probed.Path != "/mnt/aiseed/lab-nfs" {
		t.Fatalf("probe = %d %s, probed %+v", rec.Code, rec.Body.String(), probed)
	}
}
