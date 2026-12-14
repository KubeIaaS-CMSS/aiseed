package inferencecatalog

import (
	"reflect"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/inferenceapi"
)

func TestDeclaredRoutesParseStoreExportAndEditRoundTrip(t *testing.T) {
	raw := []byte(`models:
- model_id: Org/Adapter
  specs:
  - name: predict
    engine: callable
    image: org/adapter:1
    weights: {quantization: bf16, sources: [{huggingface: Org/Adapter}]}
    gpus: {vendor: nvidia}
    args: ["--port", "${API_PORT}"]
    api:
      health_endpoint: /alive
      health_probe: responds
      operations: []
      routes:
      - {name: predict, path: /predict}
      - {name: assets, path: /assets/*, upstream: /static/*, methods: [GET, HEAD]}
`)
	catalog, err := ParseYAML(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := []inferenceapi.Route{{Name: "predict", Path: "/predict", Upstream: "/predict", Methods: []string{"POST"}}, {Name: "assets", Path: "/assets/*", Upstream: "/static/*", Methods: []string{"GET", "HEAD"}}}
	api := catalog.Models[0].Specs[0].API
	if api.HealthProbe != "responds" || !reflect.DeepEqual(api.Routes, want) {
		t.Fatalf("parsed API = %+v", api)
	}
	rows, err := ToFlatStoreModels(catalog)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := FromFlatStoreModel(rows[0])
	if err != nil {
		t.Fatal(err)
	}
	exported, err := MarshalYAML(FlatCatalog{Models: []InferenceModel{restored}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(exported), "health_probe: responds") {
		t.Fatalf("export lost health probe: %s", exported)
	}
	// The YAML editor changes the document's launch args; unrelated API
	// declarations must survive save, re-import and another store round trip.
	edited := strings.Replace(string(exported), "/alive", "/ready", 1)
	reparsed, err := ParseYAML([]byte(edited))
	if err != nil {
		t.Fatal(err)
	}
	got := reparsed.Models[0].Specs[0].API
	if got.HealthEndpoint != "/ready" || got.HealthProbe != "responds" || !reflect.DeepEqual(got.Routes, want) || len(got.Operations) != 0 {
		t.Fatalf("reimported API = %+v", got)
	}
	rows, err = ToFlatStoreModels(reparsed)
	if err != nil {
		t.Fatal(err)
	}
	again, err := FromFlatStoreModel(rows[0])
	if err != nil || !reflect.DeepEqual(again.Specs[0].API, got) {
		t.Fatalf("edited API = %+v, %v", again.Specs[0].API, err)
	}
}
