package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestSharedDirectoryDeletionDefersNewMemberReader(t *testing.T) {
	r := newSaveToRig(t)
	r.nfsState(t, proto.StorageStateReady, true)
	allNodes := false
	targets := []store.StorageNode{{NodeID: r.node.ID}}
	var err error
	r.nfs, err = r.st.UpdateStorage(r.nfs.ID, store.StoragePatch{AllNodes: &allNodes, Targets: &targets})
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.st.RegisterNode("gpu-b", store.HashToken("b"), "gpu-b")
	if err != nil {
		t.Fatal(err)
	}
	grantTestNode(t, r.st, b)
	row, err := r.st.UpsertModelFile(&store.ModelFile{ModelID: r.model.ID, StorageID: r.nfs.ID, Path: "org/model", State: proto.MFPresent, Acquisition: proto.ModelAcquireImported})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := r.st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "new-member", ServedName: "new-member", ModelID: r.model.ID, State: store.DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	removed, attempted := false, false
	r.h.d.CallNode = func(_ context.Context, _ string, method string, params any) (json.RawMessage, error) {
		switch method {
		case proto.RPCStoragePeers:
			return json.RawMessage(`{"peers":[]}`), nil
		case proto.RPCRegisterPath:
			return json.RawMessage(`{"directory":{"has_payload":true},"metadata":{"entries":[{"path":".","format":"transformers"}]}}`), nil
		case proto.RPCStorageDirectoryRemove:
			// The last reference check has already passed. A real target edit
			// introduces a reader that was absent from the node reservation.
			targets = append(targets, store.StorageNode{NodeID: b.ID})
			updated, err := r.st.UpdateStorage(r.nfs.ID, store.StoragePatch{Targets: &targets})
			if err != nil {
				t.Fatal(err)
			}
			if _, applies, err := r.st.EffectiveStorageForNode(updated, b); err != nil || !applies {
				t.Fatalf("new member not applicable: %t %v", applies, err)
			}
			if err := r.st.ApplyStorageStatus(b.ID, proto.StorageStatusReport{Storages: []proto.StorageStatus{{ID: r.nfs.ID, State: proto.StorageStateReady, Path: r.nfs.Path, Writable: true}}}); err != nil {
				t.Fatal(err)
			}
			release, pinned := r.st.TryPinNodeCaches([]uint{b.ID})
			if !pinned {
				t.Fatal("fixture requires newly applicable node to be outside old node reservation")
			}
			defer release()
			attempted = true
			err = r.st.CreateInstances([]*store.Instance{{UUID: "new-member-0", DeploymentID: dep.ID, NodeID: b.ID, State: proto.InstRunning}}, [][]store.InstanceModelFile{{{ModelID: r.model.ID, ModelFileID: row.ID, HostPath: r.nfs.Path + "/org/model"}}})
			if !errors.Is(err, store.ErrStateChanged) {
				t.Errorf("reader entered in-flight shared deletion: %v", err)
			}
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
	if rec.Code != http.StatusOK || !attempted || !removed {
		t.Fatalf("deletion: HTTP %d %s attempted=%t removed=%t", rec.Code, rec.Body, attempted, removed)
	}
	if _, err := r.st.InstanceByUUID("new-member-0"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deferred reader was persisted: %v", err)
	}
	if _, err := r.st.ModelFileByID(row.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted registration remains: %v", err)
	}
}

func TestCompleteSharedDirectoryRefusesReaderCreatedDuringInspection(t *testing.T) {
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
			if release, pinned := r.st.TryPinNodeCaches([]uint{r.node.ID}); pinned {
				release()
				t.Error("launch crossed shared directory inspection")
			}
			dep, err := r.st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "late-reader", ServedName: "late-reader", ModelID: r.model.ID, State: store.DeployActive})
			if err != nil {
				t.Fatal(err)
			}
			if err := r.st.CreateInstances([]*store.Instance{{UUID: "late-reader-0", DeploymentID: dep.ID, NodeID: r.node.ID, State: proto.InstRunning}}, [][]store.InstanceModelFile{{{ModelID: r.model.ID, ModelFileID: row.ID, HostPath: "/mnt/aiseed/team-nfs/org/model"}}}); err != nil {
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
	if _, err := r.st.ModelFileByID(row.ID); err != nil || rec.Code != http.StatusConflict || removed {
		t.Fatalf("late reader protection: HTTP %d %s removed=%t record=%v", rec.Code, rec.Body, removed, err)
	}
}

func TestCompleteLocalDirectoryRefusesReaderCreatedDuringInspection(t *testing.T) {
	h, st := registerPathRig(t, "complete_directory_late_reader", func(map[string]any) string { return "{}" })
	node, err := st.NodeByUUID("node-1")
	if err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&store.Model{TenantID: 1, Source: "local", SourceID: "late-reader", Name: "late-reader"})
	if err != nil {
		t.Fatal(err)
	}
	ref := store.FileRef{ModelID: model.ID, NodeID: node.ID, StorageID: st.DefaultLocalStorageID()}
	if _, err := st.RegisterModelFile(ref, "/models/late-reader", 7); err != nil {
		t.Fatal(err)
	}
	removed := false
	h.d.CallNode = func(_ context.Context, _ string, method string, params any) (json.RawMessage, error) {
		switch method {
		case proto.RPCRegisterPath:
			if release, pinned := st.TryPinNodeCaches([]uint{node.ID}); pinned {
				release()
				t.Error("launch crossed local directory inspection")
			}
			if _, err := st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "late-reader", ServedName: "late-reader", ModelID: model.ID, NodeID: node.ID, State: store.DeployActive}); err != nil {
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
	req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(model.ID), "uuid": node.UUID}))
	rec := httptest.NewRecorder()
	h.evictModelNode(rec, req)
	if _, err := st.ModelFileAt(ref); err != nil || rec.Code != http.StatusConflict || removed {
		t.Fatalf("late reader protection: HTTP %d %s removed=%t record=%v", rec.Code, rec.Body, removed, err)
	}
}
