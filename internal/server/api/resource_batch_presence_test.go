package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestBulkFailedModelSelectionMatchesListAndLeavesHealthyModels(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	node, err := rig.st.RegisterNode("batch-presence", store.HashToken("batch-presence"), "batch-presence")
	if err != nil {
		t.Fatal(err)
	}
	var failed, healthy uint
	for i, state := range []string{proto.MFFailed, proto.MFPresent} {
		model, err := rig.st.UpsertModel(&store.Model{Name: fmt.Sprintf("presence-%d", i), Source: "local", SourceID: fmt.Sprintf("/models/presence-%d", i)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rig.st.UpsertModelFile(&store.ModelFile{ModelID: model.ID, NodeID: node.ID, State: state, Path: model.SourceID}); err != nil {
			t.Fatal(err)
		}
		if state == proto.MFFailed {
			failed = model.ID
		} else {
			healthy = model.ID
		}
	}
	rec := rig.do(rig.session, http.MethodGet, "/api/v1/models?page=1&presence=failed", "")
	var page dto.ModelPage
	if rec.Code != 200 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || page.Items[0].ID != failed {
		t.Fatalf("list: %s", rec.Body)
	}
	for _, suffix := range []string{"/preview", ""} {
		rec = rig.do(rig.session, http.MethodPost, "/api/v1/models/batch/delete"+suffix, `{"filter":{"presence":"failed"}}`)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", suffix, rec.Code, rec.Body)
		}
		var result dto.BatchResult
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if len(result.Items) != 1 || result.Items[0].ID != failed {
			t.Fatalf("%s: %s", suffix, rec.Body)
		}
		if suffix == "" && result.Items[0].Status != "succeeded" {
			t.Fatalf("delete: %s", rec.Body)
		}
	}
	if _, err := rig.st.GetModel(healthy); err != nil {
		t.Fatalf("healthy model changed: %v", err)
	}
}

func TestBulkPresenceValidationRefusesInvalidAndCrossResourceFilters(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	for _, path := range []string{"/api/v1/models/batch/delete", "/api/v1/deployments/batch/delete", "/api/v1/deployments/batch/start", "/api/v1/deployments/batch/stop", "/api/v1/deployments/batch/restart"} {
		for _, suffix := range []string{"", "/preview"} {
			for _, presence := range []string{"failed", "unknown"} {
				if path == "/api/v1/models/batch/delete" && presence == "failed" {
					continue
				}
				rec := rig.do(rig.session, http.MethodPost, path+suffix, fmt.Sprintf(`{"filter":{"presence":%q}}`, presence))
				if rec.Code != 400 {
					t.Fatalf("%s%s presence=%s: %d %s", path, suffix, presence, rec.Code, rec.Body)
				}
			}
		}
	}
	models, err := rig.st.ListModels()
	if err != nil || len(models) != 0 {
		t.Fatalf("validation changed models: %v %v", models, err)
	}
}
