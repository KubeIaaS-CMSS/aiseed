package api

import (
	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/store"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSharedDirectoryForgettingPreservesConcurrentReader(t *testing.T) {
	r := newSaveToRig(t)
	r.nfsState(t, proto.StorageStateReady, true)
	row, err := r.st.UpsertModelFile(&store.ModelFile{ModelID: r.model.ID, StorageID: r.nfs.ID, Path: "org/model", State: proto.MFPresent, Acquisition: proto.ModelAcquireImported})
	if err != nil {
		t.Fatal(err)
	}
	r.h.d.CallNode = func(_ context.Context, _ string, method string, _ any) (json.RawMessage, error) {
		switch method {
		case proto.RPCStoragePeers:
			return json.RawMessage(`{"peers":[]}`), nil
		case proto.RPCRegisterPath:
			dep, err := r.st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "concurrent", ServedName: "concurrent", ModelID: r.model.ID, State: store.DeployActive})
			if err != nil {
				t.Fatal(err)
			}
			err = r.st.CreateInstances([]*store.Instance{{UUID: "concurrent-0", DeploymentID: dep.ID, NodeID: r.node.ID, State: proto.InstRunning}}, [][]store.InstanceModelFile{{{ModelID: r.model.ID, ModelFileID: row.ID, HostPath: "/mnt/aiseed/team-nfs/org/model"}}})
			if err != nil {
				t.Fatal(err)
			}
			if err := r.st.CheckModelFilesInStorage(r.model.ID, r.nfs.ID); err == nil {
				t.Fatal("fixture did not create live reference")
			}
			return json.RawMessage(`{"directory":{"has_payload":true},"metadata":{"entries":[]}}`), nil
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
	if rec.Code != http.StatusConflict || readErr != nil {
		t.Fatalf("concurrent reader lost protected record: HTTP %d %s row=%v", rec.Code, rec.Body.String(), readErr)
	}
}
