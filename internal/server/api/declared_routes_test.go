package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/inferenceapi"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestDeclaredRouteDTOExactWireAndRoundTrip(t *testing.T) {
	const wire = `{"health_probe":"responds","routes":[{"name":"predict","path":"/predict","upstream":"/engine/predict","methods":["POST"]}],"health_endpoint":"/alive","operations":[]}`
	var contract dto.APIContract
	if err := json.Unmarshal([]byte(wire), &contract); err != nil {
		t.Fatal(err)
	}
	if contract.HealthProbe != "responds" || len(contract.Routes) != 1 {
		t.Fatalf("lost route facts: %+v", contract)
	}
	encoded, err := json.Marshal(contract)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	_ = json.Unmarshal(encoded, &got)
	_ = json.Unmarshal([]byte(wire), &want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("wire = %s", encoded)
	}
	var decoded dto.APIContract
	if err := json.Unmarshal(encoded, &decoded); err != nil || !reflect.DeepEqual(contract, decoded) {
		t.Fatalf("round trip: %+v, %v", decoded, err)
	}
	legacy, err := json.Marshal(dto.APIContract{Operations: []dto.APIOperation{}})
	if err != nil || string(legacy) != `{"operations":[]}` {
		t.Fatalf("legacy wire = %s, %v", legacy, err)
	}
}

func TestDeclaredRouteOnlyDeploymentAppearsInPlaygroundWithoutChat(t *testing.T) {
	h, st := evaluateRig(t)
	model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "org/adapter", Revision: "main", Name: "adapter", Operations: `[]`})
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("declared-route-node", store.HashToken("test-token"), "node")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(&store.Deployment{TenantID: 1, ModelID: model.ID, NodeID: node.ID, ServedName: "adapter", State: store.DeployActive, Engine: "callable", CatalogSelectionSnapshot: `{"api":{"health_probe":"responds","operations":[],"routes":[{"name":"predict","path":"/predict"}]}}`})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInstance(&store.Instance{UUID: "route-instance", DeploymentID: dep.ID, NodeID: node.ID, State: proto.InstRunning, APIPort: 30000}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.playgroundModels(rec, tenantHTTPRequest(http.MethodGet, "/api/v1/playground/models", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("catalog = %d %s", rec.Code, rec.Body)
	}
	var catalog dto.PlaygroundCatalog
	if err := json.Unmarshal(rec.Body.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog.Models) != 1 || len(catalog.Models[0].Operations) != 0 || len(catalog.Models[0].Routes) != 1 || catalog.Models[0].Routes[0].Example.Request.Endpoint != "/serve/adapter/predict" {
		t.Fatalf("catalog = %s", rec.Body)
	}
	var wire struct {
		Models []map[string]json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &wire); err != nil || string(wire.Models[0]["operations"]) != "[]" || len(wire.Models[0]["routes"]) == 0 {
		t.Fatalf("wire = %s, %v", rec.Body, err)
	}
}

func TestDeclaredRoutesViewAndTemplateExamplesUseServerContract(t *testing.T) {
	routes := declaredRoutesView([]inferenceapi.Route{{Name: "predict", Path: "/predict"}}, "org/model")
	if len(routes) != 1 || !reflect.DeepEqual(routes[0].Methods, []string{"POST"}) || routes[0].Upstream != "/predict" || routes[0].Example == nil {
		t.Fatalf("view = %+v", routes)
	}
	ex := routes[0].Example
	if ex.Request.Endpoint != "/serve/org%2Fmodel/predict" || ex.Request.Method != "POST" || string(ex.Request.Body) != "{}" || !strings.Contains(ex.Curl, ex.Request.Endpoint) {
		t.Fatalf("example = %+v", ex)
	}
	const raw = `{"health_probe":"responds","operations":[],"routes":[{"name":"predict","path":"/predict"}]}`
	var contract dto.APIContract
	if err := json.Unmarshal([]byte(raw), &contract); err != nil {
		t.Fatal(err)
	}
	enrichTemplateAPIContract(&contract, json.RawMessage(raw))
	if contract.HealthProbe != "responds" || len(contract.Routes) != 1 || contract.Routes[0].Example == nil || contract.Routes[0].Example.Request.Endpoint != "/serve/%3Cserved-model%3E/predict" {
		t.Fatalf("template = %+v", contract)
	}
	if got := declaredRoutesView([]inferenceapi.Route{{Name: "bad", Path: "/*"}}, "model"); got != nil {
		t.Fatalf("invalid route displayed: %+v", got)
	}
}
