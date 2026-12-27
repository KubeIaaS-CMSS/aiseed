package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/agent/modelscan"
	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestStorageDirectoryForceUsesFreshFactsAndPersistsOnlyAcceptedItems(t *testing.T) {
	r := newSaveToRig(t)
	root := t.TempDir()
	for _, name := range []string{"unknown", "unfinished", "empty"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range map[string]string{"unknown/custom.weights": "bytes", "unfinished/weights.part": "partial"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.st.ApplyStorageStatus(r.node.ID, proto.StorageStatusReport{Storages: []proto.StorageStatus{{ID: r.nfs.ID, State: proto.StorageStateReady, Path: root, Writable: true}}}); err != nil {
		t.Fatal(err)
	}
	inspections := 0
	r.h.d.CallNode = func(ctx context.Context, uuid, method string, params any) (json.RawMessage, error) {
		if uuid != r.node.UUID || method != proto.RPCRegisterPath {
			t.Fatalf("unexpected RPC %s/%s", uuid, method)
		}
		p := params.(map[string]any)
		if p["inspect_directory"] != true || p["storage_id"] != r.nfs.ID {
			t.Fatalf("missing scoped directory facts: %v", p)
		}
		path := p["path"].(string)
		report, err := modelscan.ParseMetadataWithin(ctx, root, path)
		if err != nil {
			return nil, err
		}
		size, facts, err := modelscan.InspectModelDir(ctx, path)
		if err != nil {
			return nil, err
		}
		inspections++
		return json.Marshal(registerPathResponse{Path: path, SizeBytes: size, Metadata: &report, Directory: &facts})
	}
	for _, force := range []bool{false, true} {
		body := fmt.Sprintf(`{"items":[{"rel_path":"unknown","force":%t},{"rel_path":"unfinished","force":%t},{"rel_path":"empty","force":%t}]}`, force, force, force)
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req = req.WithContext(auth.WithPrincipal(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(r.nfs.ID)}), auth.Principal{TenantID: 1}))
		rec := httptest.NewRecorder()
		r.h.importStorageModels(rec, req)
		var response struct {
			Imported []struct {
				RelPath string `json:"rel_path"`
				Warning struct {
					Code string `json:"code"`
				} `json:"directory_warning"`
			} `json:"imported"`
			Failed []struct {
				RelPath string `json:"rel_path"`
				Detail  struct {
					Code string `json:"code"`
				} `json:"error_detail"`
			} `json:"failed"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || rec.Code != 200 {
			t.Fatalf("HTTP %d: %s (%v)", rec.Code, rec.Body.String(), err)
		}
		if !force && (len(response.Imported) != 0 || len(response.Failed) != 3) {
			t.Fatalf("ordinary import accepted invalid directories: %s", rec.Body.String())
		}
		if force && (len(response.Imported) != 1 || response.Imported[0].RelPath != "unknown" || response.Imported[0].Warning.Code != "MODEL_DIRECTORY_RECOGNITION" || len(response.Failed) != 2) {
			t.Fatalf("forced import contract: %s", rec.Body.String())
		}
		for _, failed := range response.Failed {
			if failed.RelPath == "unfinished" && failed.Detail.Code != "MODEL_DIRECTORY_UNFINISHED" || failed.RelPath == "empty" && failed.Detail.Code != "MODEL_DIRECTORY_EMPTY" {
				t.Fatalf("incorrect refusal: %s", rec.Body.String())
			}
		}
		files, err := r.st.ModelFilesInStorage(r.nfs.ID)
		if err != nil || len(files) != len(response.Imported) {
			t.Fatalf("unexpected persistent rows: %+v %v", files, err)
		}
		if force && (files[0].Path != "unknown" || files[0].Acquisition != proto.ModelAcquireImported || files[0].State != proto.MFPresent) {
			t.Fatalf("wrong model file: %+v", files[0])
		}
	}
	if inspections != 6 {
		t.Fatalf("reused preview instead of fresh facts: %d inspections", inspections)
	}
}

func TestRegisterExistingModelDirectoryForceReturnsWarning(t *testing.T) {
	h, st := registerPathRig(t, "existing_directory_force", func(params map[string]any) string {
		if params["inspect_directory"] != true {
			t.Fatalf("missing directory inspection: %v", params)
		}
		return `{"path":"/models/custom","size_bytes":7,"directory":{"has_payload":true},"metadata":{"entries":[]}}`
	})
	m, err := st.UpsertModel(&store.Model{TenantID: 1, Source: "local", SourceID: "custom", Name: "custom"})
	if err != nil {
		t.Fatal(err)
	}
	req := tenantHTTPRequest(http.MethodPost, "/", strings.NewReader(`{"node_uuid":"node-1","path":"/models/custom","force":true}`))
	req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(m.ID)}))
	rec := httptest.NewRecorder()
	h.registerModelPath(rec, req)
	var result struct {
		Status  string `json:"status"`
		Warning struct {
			Code string `json:"code"`
		} `json:"directory_warning"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != 200 || result.Status != "registered" || result.Warning.Code != "MODEL_DIRECTORY_RECOGNITION" {
		t.Fatalf("HTTP %d: %s (%v)", rec.Code, rec.Body.String(), err)
	}
	node, _ := st.NodeByUUID("node-1")
	file, err := st.ModelFileAt(store.FileRef{ModelID: m.ID, NodeID: node.ID})
	if err != nil || file.Path != "/models/custom" || file.SizeBytes != 7 {
		t.Fatalf("registration not stored: %+v %v", file, err)
	}
}
