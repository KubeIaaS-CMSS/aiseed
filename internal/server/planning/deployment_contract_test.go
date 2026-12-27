package planning

import (
	"encoding/json"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/inferenceapi"
	"aiseed.ai/aiseed/internal/server/parallelism"
	"aiseed.ai/aiseed/internal/server/scheduler"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestStoredLaunchKeepsTemplateContractWithEditableModelOperations(t *testing.T) {
	model := &store.Model{Name: "fixture", Operations: `[{"type":"openai.chat"}]`}
	node := &store.Node{UUID: "node", GPUs: []store.GPU{{Index: 0, Vendor: "nvidia", MemoryTotal: 80 << 30}}}
	dep := &store.Deployment{TenantID: 1, ID: 7, Engine: "callable", ServedName: "fixture", Image: "fixture:local",
		CatalogSelectionSnapshot: `{"engine":"callable","entrypoint":["python"],"extra_args":["serve.py","--port","${API_PORT}"],"api":{"health_endpoint":"/ready","health_probe":"responds","operations":[],"routes":[{"name":"score","path":"/score"}],"tokenizer_ref":"org/tokenizer"}}`}
	req, _, _, err := DeploymentLaunch(dep, nil, node, model, nil)
	if err != nil {
		t.Fatal(err)
	}
	var contract inferenceapi.Contract
	if err := json.Unmarshal(req.APIContract, &contract); err != nil {
		t.Fatal(err)
	}
	if contract.HealthEndpoint != "/ready" || contract.HealthProbe != proto.HealthProbeResponds || len(contract.Routes) != 1 || contract.Routes[0].Path != "/score" || contract.TokenizerRef != "org/tokenizer" || len(contract.Operations) != 1 || contract.Operations[0].Type != "openai.chat" {
		t.Fatalf("template facts or editable operations lost: %+v", contract)
	}
	plan, err := ResolveAllocatedLaunch(req, []int{0}, 1, parallelism.Spec{}, 31000, nil, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Resolved.HealthPath != "/ready" || plan.Resolved.HealthProbe != proto.HealthProbeResponds {
		t.Fatalf("runtime health contract lost: %+v", plan.Resolved)
	}
	refusal := agentCapabilityRefusal([]string{proto.CapNetworkUpdate}, "", node, plan.Resolved)
	if refusal == nil || refusal.Code != scheduler.ReasonAgentCapabilityMissing || refusal.Params["capability"] != proto.CapHealthProbeResponds {
		t.Fatalf("old agent was not refused: %+v", refusal)
	}
	if refusal := agentCapabilityRefusal([]string{proto.CapHealthProbeResponds}, "", node, plan.Resolved); refusal != nil {
		t.Fatalf("capable agent refused: %+v", refusal)
	}
}
