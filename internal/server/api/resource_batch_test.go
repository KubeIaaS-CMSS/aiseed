package api

import (
	"aiseed.ai/aiseed/internal/server/store"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBulkModelDeletePartialStableIDsAndFilesUntouched(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	one, _ := rig.st.UpsertModel(&store.Model{Source: "local", SourceID: "/models/one", Name: "one"})
	two, _ := rig.st.UpsertModel(&store.Model{Source: "local", SourceID: "/models/two", Name: "two"})
	_, err := rig.st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "using-two", ModelID: two.ID, State: store.DeployStopped})
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"ids":[%d,%d,%d,999999,0]}`, one.ID, two.ID, one.ID)
	rec := rig.do(rig.session, "POST", "/api/v1/models/batch/delete", body)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var out struct {
		Items []struct {
			ID     uint   `json:"id"`
			Status string `json:"status"`
			Error  *struct {
				Code string `json:"code"`
			} `json:"error,omitempty"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 4 || out.Items[0].ID != one.ID || out.Items[0].Status != "succeeded" || out.Items[1].Error.Code != ErrorModelInUse || out.Items[2].Error.Code != "NOT_FOUND" || out.Items[3].Status != "failed" {
		t.Fatalf("%s", rec.Body)
	}
	if _, err := rig.st.GetModel(one.ID); err == nil {
		t.Fatal("model not deleted")
	}
	if _, err := rig.st.GetModel(two.ID); err != nil {
		t.Fatal("referenced model deleted")
	}
}

func TestBulkSelectionValidationZeroWritesAndPreview(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	m, _ := rig.st.UpsertModel(&store.Model{Name: "target", Source: "local", SourceID: "/models/target"})
	for _, body := range []string{`{}`, `{"ids":[]}`, `{"filter":null}`, `{"ids":[1],"filter":{}}`, `{"filter":{"source":"bogus"}}`, `{"filter":{"unknown":"x"}}`, `{"ids":[1],"force":true}`, `{"ids":[1]} {}`} {
		rec := rig.do(rig.session, "POST", "/api/v1/models/batch/delete", body)
		if rec.Code != 400 {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	ids := []string{}
	for i := 0; i < 101; i++ {
		ids = append(ids, fmt.Sprint(i+1))
	}
	rec := rig.do(rig.session, "POST", "/api/v1/models/batch/delete", `{"ids":[`+strings.Join(ids, ",")+`]}`)
	if rec.Code != 400 {
		t.Fatalf("bound: %d %s", rec.Code, rec.Body)
	}
	if _, err := rig.st.GetModel(m.ID); err != nil {
		t.Fatal("validation wrote")
	}
	rec = rig.do(rig.session, "POST", "/api/v1/models/batch/delete/preview", `{"filter":{"q":"target","source":"local"}}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"name":"target"`) || !strings.Contains(rec.Body.String(), `"max_items":100`) {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body)
	}
	if _, err := rig.st.GetModel(m.ID); err != nil {
		t.Fatal("preview wrote")
	}
	rec = rig.do(rig.session, "POST", "/api/v1/models/batch/delete", `{"filter":{"q":"unmatched"}}`)
	if rec.Code != 400 {
		t.Fatalf("empty filter: %d %s", rec.Code, rec.Body)
	}
}

func TestBulkDeploymentActionsUseLifecycleAndFilter(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	a, _ := rig.st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "batch-a", State: store.DeployStopped, Replicas: 1})
	b, _ := rig.st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "batch-b", State: store.DeployStopped, Replicas: 1})
	for _, tc := range []struct {
		action, body string
		state        store.DeploymentState
	}{
		{"start", `{"filter":{"q":"batch-","state":"stopped"}}`, store.DeployActive},
		{"restart", fmt.Sprintf(`{"ids":[%d],"strategy":"all"}`, a.ID), store.DeployActive},
		{"restart", fmt.Sprintf(`{"ids":[%d]}`, a.ID), store.DeployActive},
		{"stop", fmt.Sprintf(`{"ids":[%d]}`, a.ID), store.DeployStopped},
		{"delete", fmt.Sprintf(`{"ids":[%d]}`, a.ID), store.DeployDeleting},
	} {
		rec := rig.do(rig.session, "POST", "/api/v1/deployments/batch/"+tc.action, tc.body)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"status":"succeeded"`) {
			t.Fatalf("%s: %d %s", tc.action, rec.Code, rec.Body)
		}
		dep, _ := rig.st.GetDeployment(a.ID)
		if dep.State != tc.state {
			t.Fatalf("%s state %s", tc.action, dep.State)
		}
	}
	if dep, _ := rig.st.GetDeployment(b.ID); dep.State != store.DeployActive {
		t.Fatal("filter start missed b")
	}
	rec := rig.do(rig.session, "POST", "/api/v1/deployments/batch/restart", fmt.Sprintf(`{"ids":[%d,%d,999999]}`, a.ID, b.ID))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), ErrorDeploymentNotActive) || !strings.Contains(rec.Body.String(), `"status":"succeeded"`) || !strings.Contains(rec.Body.String(), `"code":"NOT_FOUND"`) {
		t.Fatalf("partial: %d %s", rec.Code, rec.Body)
	}
	for _, body := range []string{fmt.Sprintf(`{"ids":[%d],"strategy":"bogus"}`, b.ID), fmt.Sprintf(`{"ids":[%d],"force":true}`, b.ID)} {
		rec = rig.do(rig.session, "POST", "/api/v1/deployments/batch/restart", body)
		if rec.Code != 400 {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
}

func TestBulkDeploymentExplicitIDsCannotReadOrMutateAnotherTenant(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	other := store.Tenant{Slug: "batch-foreign", Name: "Foreign Batch Tenant", Status: store.TenantStatusActive}
	if err := rig.st.DB().Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	foreign, err := rig.st.CreateDeployment(&store.Deployment{TenantID: other.ID, Name: "secret-foreign-deployment", State: store.DeployStopped, Replicas: 1})
	if err != nil {
		t.Fatal(err)
	}

	for _, action := range []string{"start", "stop", "restart", "delete"} {
		for _, preview := range []bool{true, false} {
			path := "/api/v1/deployments/batch/" + action
			if preview {
				path += "/preview"
			}
			body := fmt.Sprintf(`{"ids":[%d]}`, foreign.ID)
			rec := rig.do(rig.session, http.MethodPost, path, body)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s preview=%t status=%d body=%s", action, preview, rec.Code, rec.Body)
			}
			if strings.Contains(rec.Body.String(), foreign.Name) {
				t.Fatalf("%s preview=%t leaked foreign deployment name: %s", action, preview, rec.Body)
			}
			if preview && !strings.Contains(rec.Body.String(), `"status":"ineligible"`) {
				t.Fatalf("%s preview did not reject foreign ID: %s", action, rec.Body)
			}
			if !preview && !strings.Contains(rec.Body.String(), `"status":"failed"`) {
				t.Fatalf("%s execution did not reject foreign ID: %s", action, rec.Body)
			}
			current, err := rig.st.GetDeployment(foreign.ID)
			if err != nil {
				t.Fatalf("foreign deployment disappeared: %v", err)
			}
			if current.State != store.DeployStopped {
				t.Fatalf("%s preview=%t mutated foreign deployment: state=%s", action, preview, current.State)
			}
		}
	}
}

func TestBulkModelExplicitIDsCannotReadOrMutateAnotherTenant(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	other := store.Tenant{Slug: "model-batch-foreign", Name: "Foreign Model Tenant", Status: store.TenantStatusActive}
	if err := rig.st.DB().Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	foreign, err := rig.st.UpsertModel(&store.Model{TenantID: other.ID, Source: "local", SourceID: "/secret/foreign", Name: "secret-foreign-model"})
	if err != nil {
		t.Fatal(err)
	}

	for _, preview := range []bool{true, false} {
		path := "/api/v1/models/batch/delete"
		if preview {
			path += "/preview"
		}
		rec := rig.do(rig.session, http.MethodPost, path, fmt.Sprintf(`{"ids":[%d]}`, foreign.ID))
		if rec.Code != http.StatusOK {
			t.Fatalf("preview=%t status=%d body=%s", preview, rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), foreign.Name) {
			t.Fatalf("preview=%t leaked foreign model name: %s", preview, rec.Body)
		}
		if preview && !strings.Contains(rec.Body.String(), `"status":"ineligible"`) {
			t.Fatalf("preview did not reject foreign model ID: %s", rec.Body)
		}
		if !preview && !strings.Contains(rec.Body.String(), `"status":"failed"`) {
			t.Fatalf("execution did not reject foreign model ID: %s", rec.Body)
		}
		if _, err := rig.st.GetModelForTenant(foreign.ID, other.ID); err != nil {
			t.Fatalf("foreign model disappeared: %v", err)
		}
	}
}

func TestBulkRoutesAuthenticationMethodsAndMissing(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	for _, resource := range []string{"models", "deployments"} {
		for _, action := range []string{"delete", "start", "stop", "restart"} {
			if resource == "models" && action != "delete" {
				continue
			}
			for _, suffix := range []string{"", "/preview"} {
				path := "/api/v1/" + resource + "/batch/" + action + suffix
				if rec := rig.do("", http.MethodPost, path, `{"ids":[1]}`); rec.Code != 401 {
					t.Fatalf("auth %s %d", path, rec.Code)
				}
				if rec := rig.do(rig.session, http.MethodTrace, path, ""); rec.Code != 405 {
					t.Fatalf("method %s %d", path, rec.Code)
				}
			}
		}
		if rec := rig.do(rig.session, "POST", "/api/v1/"+resource+"/batch/force", `{"ids":[1]}`); rec.Code != 404 {
			t.Fatalf("unknown %d", rec.Code)
		}
	}
}

func TestBulkFilteredBoundsRejectBeforeAnyMutation(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	for i := 0; i < 101; i++ {
		_, err := rig.st.UpsertModel(&store.Model{Name: fmt.Sprintf("bounded-%03d", i), Source: "local", SourceID: fmt.Sprintf("/bounded/%d", i)})
		if err != nil {
			t.Fatal(err)
		}
		_, err = rig.st.CreateDeployment(&store.Deployment{TenantID: 1, Name: fmt.Sprintf("bounded-%03d", i), State: store.DeployStopped})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, resource := range []string{"models", "deployments"} {
		action := "delete"
		if resource == "deployments" {
			action = "start"
		}
		for _, suffix := range []string{"", "/preview"} {
			rec := rig.do(rig.session, "POST", "/api/v1/"+resource+"/batch/"+action+suffix, `{"filter":{"q":"bounded-"}}`)
			if rec.Code != 400 || !strings.Contains(rec.Body.String(), "BATCH_SELECTION_INVALID") {
				t.Fatalf("%s%s: %d %s", resource, suffix, rec.Code, rec.Body)
			}
		}
	}
	models, _ := rig.st.ListModels()
	if len(models) != 101 {
		t.Fatalf("deleted %d", len(models))
	}
	deps, _ := rig.st.ListDeployments()
	for _, dep := range deps {
		if dep.State != store.DeployStopped {
			t.Fatal("bounds wrote state")
		}
	}
}

func TestBulkModelFilterUsesSourceIDAndOperationPredicates(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	a, _ := rig.st.UpsertModel(&store.Model{Name: "search-a", Source: "huggingface", SourceID: "org/A", Operations: `[{"type":"openai.chat","endpoint":"/v1"}]`})
	b, _ := rig.st.UpsertModel(&store.Model{Name: "search-b", Source: "modelscope", SourceID: "org/A", Operations: `[{"type":"openai.chat","endpoint":"/v1"}]`})
	rec := rig.do(rig.session, "POST", "/api/v1/models/batch/delete", `{"filter":{"q":"SEARCH","source":"huggingface","source_id":"ORG/a","operation":"openai.chat"}}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), fmt.Sprintf(`"id":%d,"status":"succeeded"`, a.ID)) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if _, err := rig.st.GetModel(b.ID); err != nil {
		t.Fatal("source filter ignored")
	}
}

func TestBulkPreviewAndExecutionRespectTokenScope(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	read := rig.mint("read")
	write := rig.mint("write")
	for _, resource := range []string{"models", "deployments"} {
		for _, suffix := range []string{"", "/preview"} {
			path := "/api/v1/" + resource + "/batch/delete" + suffix
			if rec := rig.do(read, "POST", path, `{"ids":[999999]}`); rec.Code != 403 {
				t.Fatalf("read %s %d", path, rec.Code)
			}
			// Tokens minted by this administrator retain the single-item write permission.
			want := 200
			if rec := rig.do(write, "POST", path, `{"ids":[999999]}`); rec.Code != want {
				t.Fatalf("write %s %d %s", path, rec.Code, rec.Body)
			}
		}
	}
}

func TestBulkFilterStorageFailureIsServerError(t *testing.T) {
	rig := newTokenRig(t)
	if err := rig.st.Close(); err != nil {
		t.Fatal(err)
	}
	handlers := &apiHandlers{d: Deps{Store: rig.st}}
	for _, resource := range []string{"models", "deployments"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/"+resource+"/batch/delete", strings.NewReader(`{"filter":{}}`))
		rec := httptest.NewRecorder()
		if resource == "models" {
			handlers.modelBatch(rec, req, false)
		} else {
			handlers.batchDeploymentAction("delete", false)(rec, req)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("%s storage failure: %d %s", resource, rec.Code, rec.Body)
		}
	}
}
