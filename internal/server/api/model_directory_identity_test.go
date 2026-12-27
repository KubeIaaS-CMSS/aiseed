package api

import (
	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/store"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSharedDirectoryDeletionRejectsChangedStorageDuringInspection(t *testing.T) {
	for _, mutation := range []string{"node_path", "storage_path", "membership"} {
		t.Run(mutation, func(t *testing.T) {
			r := newSaveToRig(t)
			r.nfsState(t, proto.StorageStateReady, true)
			row, err := r.st.UpsertModelFile(&store.ModelFile{ModelID: r.model.ID, StorageID: r.nfs.ID, Path: "org/model", State: proto.MFPresent, Acquisition: proto.ModelAcquireImported})
			if err != nil {
				t.Fatal(err)
			}
			removed := false
			r.h.d.CallNode = func(_ context.Context, _ string, method string, params any) (json.RawMessage, error) {
				switch method {
				case proto.RPCStoragePeers:
					return json.RawMessage(`{"peers":[]}`), nil
				case proto.RPCRegisterPath:
					var err error
					switch mutation {
					case "node_path":
						err = r.st.SetStorageNodePath(r.nfs.ID, r.node.ID, "/mnt/replacement")
					case "storage_path":
						replacement := "/mnt/replacement"
						_, err = r.st.UpdateStorage(r.nfs.ID, store.StoragePatch{Path: &replacement})
					case "membership":
						all := false
						_, err = r.st.UpdateStorage(r.nfs.ID, store.StoragePatch{AllNodes: &all})
					}
					if err != nil {
						t.Fatal(err)
					}
					return json.RawMessage(`{"directory":{"has_payload":true},"metadata":{"entries":[{"path":".","format":"transformers"}]}}`), nil
				case proto.RPCStorageDirectoryRemove:
					removed = true
					return directoryRemovalAck(t, params, false), nil
				default:
					t.Fatalf("unexpected RPC %s", method)
					return nil, nil
				}
			}
			req := tenantHTTPRequest(http.MethodDelete, "/", nil)
			req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(r.model.ID), "storage_id": fmt.Sprint(r.nfs.ID)}))
			rec := httptest.NewRecorder()
			r.h.deleteModelInStorage(rec, req)
			after, err := r.st.ModelFileByID(row.ID)
			if rec.Code != http.StatusConflict || removed || err != nil || after.State != proto.MFPresent || after.TransferID != "" {
				t.Fatalf("changed parent allowed deletion: HTTP=%d body=%s dispatched=%v row=%+v err=%v", rec.Code, rec.Body, removed, after, err)
			}
		})
	}
}

func TestAgentRetainedSharedDirectoryDefersConcurrentReader(t *testing.T) {
	r := newSaveToRig(t)
	r.nfsState(t, proto.StorageStateReady, true)
	row, err := r.st.UpsertModelFile(&store.ModelFile{ModelID: r.model.ID, StorageID: r.nfs.ID, Path: "org/model", State: proto.MFPresent, Acquisition: proto.ModelAcquireImported})
	if err != nil {
		t.Fatal(err)
	}
	r.h.d.CallNode = func(_ context.Context, _ string, method string, params any) (json.RawMessage, error) {
		switch method {
		case proto.RPCStoragePeers:
			return json.RawMessage(`{"peers":[]}`), nil
		case proto.RPCRegisterPath:
			return json.RawMessage(`{"directory":{"has_payload":true},"metadata":{"entries":[{"path":".","format":"transformers"}]}}`), nil
		case proto.RPCStorageDirectoryRemove:
			dep, err := r.st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "concurrent", ServedName: "concurrent", ModelID: r.model.ID, State: store.DeployActive})
			if err != nil {
				t.Fatal(err)
			}
			err = r.st.CreateInstances([]*store.Instance{{UUID: "concurrent-0", DeploymentID: dep.ID, NodeID: r.node.ID, State: proto.InstRunning}}, [][]store.InstanceModelFile{{{ModelID: r.model.ID, ModelFileID: row.ID, HostPath: "/mnt/aiseed/team-nfs/org/model"}}})
			if !errors.Is(err, store.ErrStateChanged) {
				t.Fatalf("reader entered in-flight removal: %v", err)
			}
			if _, err := r.st.InstanceByUUID("concurrent-0"); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("refused reader persisted: %v", err)
			}
			return directoryRemovalAck(t, params, true), nil
		default:
			t.Fatalf("unexpected RPC %s", method)
			return nil, nil
		}
	}
	req := tenantHTTPRequest(http.MethodDelete, "/", nil)
	req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(r.model.ID), "storage_id": fmt.Sprint(r.nfs.ID)}))
	rec := httptest.NewRecorder()
	r.h.deleteModelInStorage(rec, req)
	_, readErr := r.st.ModelFileByID(row.ID)
	var result struct {
		FilesRetained bool `json:"files_retained"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || !errors.Is(readErr, store.ErrNotFound) || !result.FilesRetained {
		t.Fatalf("retained directory removal: HTTP %d %s row=%v", rec.Code, rec.Body.String(), readErr)
	}
}

func TestLocalDirectoryForgettingPreservesReplacedRegistration(t *testing.T) {
	h, st := registerPathRig(t, "directory_replaced", func(map[string]any) string { return "{}" })
	node, err := st.NodeByUUID("node-1")
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.UpsertModel(&store.Model{TenantID: 1, Source: "local", SourceID: "example", Name: "example"})
	if err != nil {
		t.Fatal(err)
	}
	ref := store.FileRef{ModelID: m.ID, NodeID: node.ID, StorageID: st.DefaultLocalStorageID()}
	if _, err := st.RegisterModelFile(ref, "/models/old", 7); err != nil {
		t.Fatal(err)
	}
	h.d.CallNode = func(_ context.Context, _ string, method string, params any) (json.RawMessage, error) {
		if method != proto.RPCRegisterPath {
			t.Fatalf("unexpected RPC %s", method)
		}
		if _, err := st.RegisterModelFile(ref, "/models/new", 9); err != nil {
			t.Fatal(err)
		}
		return json.RawMessage(`{"directory":{"has_payload":true},"metadata":{"entries":[]}}`), nil
	}
	req := tenantHTTPRequest(http.MethodDelete, "/", nil)
	req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(m.ID), "uuid": node.UUID}))
	rec := httptest.NewRecorder()
	h.evictModelNode(rec, req)
	mf, err := st.ModelFileAt(ref)
	if rec.Code != http.StatusConflict || err != nil || mf.Path != "/models/new" {
		t.Fatalf("replaced uninspected registration lost: HTTP %d %s row=%+v err=%v", rec.Code, rec.Body.String(), mf, err)
	}
}

func TestLocalDirectoryForgettingPreservesDeletedAndRecreatedRegistration(t *testing.T) {
	h, st := registerPathRig(t, "review_deleted_recreated", func(map[string]any) string { return "{}" })
	node, err := st.NodeByUUID("node-1")
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.UpsertModel(&store.Model{TenantID: 1, Source: "local", SourceID: "example", Name: "example"})
	if err != nil {
		t.Fatal(err)
	}
	ref := store.FileRef{ModelID: m.ID, NodeID: node.ID, StorageID: st.DefaultLocalStorageID()}
	if _, err := st.RegisterModelFile(ref, "/models/old", 7); err != nil {
		t.Fatal(err)
	}
	h.d.CallNode = func(_ context.Context, _ string, method string, params any) (json.RawMessage, error) {
		if method != proto.RPCRegisterPath {
			t.Fatalf("unexpected RPC %s", method)
		}
		old, err := st.ModelFileAt(ref)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteModelFileRow(old.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegisterModelFile(ref, "/models/new", 9); err != nil {
			t.Fatal(err)
		}
		return json.RawMessage(`{"directory":{"has_payload":true},"metadata":{"entries":[]}}`), nil
	}
	req := tenantHTTPRequest(http.MethodDelete, "/", nil)
	req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(m.ID), "uuid": node.UUID}))
	rec := httptest.NewRecorder()
	h.evictModelNode(rec, req)
	mf, err := st.ModelFileAt(ref)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"MODEL_DIRECTORY_CHANGED"`) || err != nil || mf.Path != "/models/new" {
		t.Fatalf("replaced uninspected registration lost: HTTP %d %s row=%+v err=%v", rec.Code, rec.Body.String(), mf, err)
	}
}
