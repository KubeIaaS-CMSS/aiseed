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

func TestRegisteredDirectoryUnknownRemovalWithdrawsFile(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprint("shared=", shared), func(t *testing.T) {
			r := newSaveToRig(t)
			r.nfsState(t, proto.StorageStateReady, true)
			storageID, nodeID, path := r.st.DefaultLocalStorageID(), r.node.ID, "/models/example"
			acquisition := proto.ModelAcquireRegistered
			if shared {
				storageID, nodeID, path, acquisition = r.nfs.ID, 0, "org/model", proto.ModelAcquireImported
			}
			row, err := r.st.UpsertModelFile(&store.ModelFile{ModelID: r.model.ID, StorageID: storageID, NodeID: nodeID, Path: path, State: proto.MFPresent, Acquisition: acquisition})
			if err != nil {
				t.Fatal(err)
			}
			mutated := false
			r.h.d.CallNode = func(_ context.Context, _ string, method string, _ any) (json.RawMessage, error) {
				switch method {
				case proto.RPCStoragePeers:
					return json.RawMessage(`{"peers":[]}`), nil
				case proto.RPCRegisterPath:
					return json.RawMessage(`{"directory":{"has_payload":true},"metadata":{"entries":[{"path":".","format":"transformers"}]}}`), nil
				default:
					mutated = true
					return nil, context.DeadlineExceeded
				}
			}
			req := httptest.NewRequest(http.MethodDelete, "/", nil)
			params := map[string]string{"id": fmt.Sprint(r.model.ID), "uuid": r.node.UUID, "storage_id": fmt.Sprint(storageID)}
			req = req.WithContext(chiRouteContext(req.Context(), params))
			rec := httptest.NewRecorder()
			if shared {
				r.h.deleteModelInStorage(rec, req)
			} else {
				r.h.evictModelNode(rec, req)
			}
			if rec.Code != http.StatusConflict || !mutated {
				t.Fatalf("removal not attempted: %d %s", rec.Code, rec.Body)
			}
			after, err := r.st.ModelFileByID(row.ID)
			if err != nil {
				t.Fatal(err)
			}
			if after.Ready() || after.State != proto.MFDeleting || after.TransferID == "" {
				t.Errorf("uncertain remote mutation left readable/unrecoverable row: %+v", after)
			}
			if _, err := r.st.RegisterModelFile(store.FileRef{ModelID: row.ModelID, StorageID: row.StorageID, NodeID: row.NodeID}, path, 10); !errors.Is(err, store.ErrCacheDeletionPending) {
				t.Errorf("unconfirmed removal permits replacement: %v", err)
			}
			model, err := r.st.GetModel(row.ModelID)
			if err != nil {
				t.Fatal(err)
			}
			if task, ok := r.st.ModelFileTask(after, model); ok {
				t.Errorf("reconnect sent unguarded task for adopted directory: %+v", task)
			}
		})
	}
}

func directoryRemovalAck(t *testing.T, params any, retained bool) json.RawMessage {
	t.Helper()
	request, ok := params.(proto.DirectoryRemoveParams)
	if !ok {
		t.Fatalf("untyped directory removal request %T", params)
	}
	path := request.Path
	if path == "" {
		path = "/mnt/models/" + request.RelPath
	}
	raw, err := json.Marshal(proto.DirectoryRemoveResult{StorageID: request.StorageID, RelPath: request.RelPath, Path: path, DeletionID: request.DeletionID, Removed: !retained, FilesRetained: retained})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestRegisteredDirectoryRetryUsesPersistedIntent(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprint("shared=", shared), func(t *testing.T) {
			r := newSaveToRig(t)
			r.nfsState(t, proto.StorageStateReady, true)
			sid, nid, path, acquisition := r.st.DefaultLocalStorageID(), r.node.ID, "/models/example", proto.ModelAcquireRegistered
			if shared {
				sid, nid, path, acquisition = r.nfs.ID, 0, "org/model", proto.ModelAcquireImported
			}
			row, err := r.st.UpsertModelFile(&store.ModelFile{ModelID: r.model.ID, StorageID: sid, NodeID: nid, Path: path, State: proto.MFPresent, Acquisition: acquisition})
			if err != nil {
				t.Fatal(err)
			}
			attempt, inspections := 0, 0
			token := ""
			r.h.d.CallNode = func(_ context.Context, _ string, method string, params any) (json.RawMessage, error) {
				switch method {
				case proto.RPCStoragePeers:
					return json.RawMessage(`{"peers":[]}`), nil
				case proto.RPCRegisterPath:
					inspections++
					return json.RawMessage(`{"directory":{"has_payload":true},"metadata":{"entries":[{"path":".","format":"transformers"}]}}`), nil
				case proto.RPCStorageDirectoryRemove:
					request := params.(proto.DirectoryRemoveParams)
					attempt++
					if token == "" {
						token = request.DeletionID
					}
					if token == "" || token != request.DeletionID {
						t.Fatalf("retry changed identity: %+v", request)
					}
					if attempt == 1 {
						return nil, context.DeadlineExceeded
					}
					if attempt == 2 {
						return json.RawMessage(`{"removed":true}`), nil
					} // legacy/unbound response must never consume the fence
					return directoryRemovalAck(t, params, false), nil
				default:
					t.Fatalf("unexpected fallback RPC %s", method)
					return nil, nil
				}
			}
			for i := 1; i <= 3; i++ {
				req := httptest.NewRequest(http.MethodDelete, "/", nil)
				req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(r.model.ID), "uuid": r.node.UUID, "storage_id": fmt.Sprint(sid)}))
				rec := httptest.NewRecorder()
				if shared {
					r.h.deleteModelInStorage(rec, req)
				} else {
					r.h.evictModelNode(rec, req)
				}
				if i < 3 {
					current, err := r.st.ModelFileByID(row.ID)
					if rec.Code != http.StatusConflict || err != nil || current.State != proto.MFDeleting {
						t.Fatalf("lost fence attempt=%d HTTP=%d row=%+v err=%v", i, rec.Code, current, err)
					}
				} else if rec.Code != http.StatusOK {
					t.Fatalf("retry did not complete: %d %s", rec.Code, rec.Body)
				}
			}
			if inspections != 1 {
				t.Fatalf("retry re-inspected replacement/missing path %d times", inspections)
			}
			if _, err := r.st.ModelFileByID(row.ID); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("confirmed registration remains: %v", err)
			}
		})
	}
}
