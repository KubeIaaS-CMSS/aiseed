package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/store"
)

func requestTestTenantID(t *testing.T, st *store.Store) uint {
	t.Helper()
	var tenant store.Tenant
	if err := st.DB().Where("slug = ?", "default").First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	return tenant.ID
}

func TestAIConfigModelSourceWireAndFieldExclusivity(t *testing.T) {
	trig := newAIConfigRig(t)
	depID := seedAIChatDeployment(t, trig.store, "internal-chat", `["text"]`, proto.InstRunning, 31001)
	internal := trig.do(t, http.MethodPost, "/api/v1/ai/configs", fmt.Sprintf(`{"name":"internal","source":"inference_service","deployment_id":%d}`, depID))
	if internal.Code != http.StatusCreated {
		t.Fatalf("internal create = %d %s", internal.Code, internal.Body.String())
	}
	rows := trig.config(t, 1)
	if rows.Source != "inference_service" {
		t.Fatalf("source = %q", rows.Source)
	}
	if c, err := trig.store.AIConfigByID(1); err != nil || c.DeploymentID == nil || *c.DeploymentID != depID || c.BaseURL != "" || c.APIKey != "" || c.ProxyMode != "" || c.ImageInput {
		t.Fatalf("stored internal config = %+v err=%v", c, err)
	}

	for _, body := range []string{
		fmt.Sprintf(`{"name":"mixed","source":"inference_service","deployment_id":%d,"base_url":"https://example.com/v1"}`, depID),
		`{"name":"missing","source":"inference_service"}`,
		`{"name":"unknown","source":"something_else","base_url":"https://example.com/v1","model":"m"}`,
	} {
		rec := trig.do(t, http.MethodPost, "/api/v1/ai/configs", body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"FIELD_INVALID"`) {
			t.Fatalf("body %s = %d %s", body, rec.Code, rec.Body.String())
		}
	}
}

func TestAIConfigSwitchToInferenceClearsExternalFields(t *testing.T) {
	trig := newAIConfigRig(t)
	id := trig.create(t, `{"name":"external","base_url":"https://example.com/v1","api_key":"secret","model":"m","proxy_mode":"direct","image_input":true}`)
	depID := seedAIChatDeployment(t, trig.store, "switch-chat", `["text"]`, proto.InstRunning, 31003)
	path := fmt.Sprintf("/api/v1/ai/configs/%d", id)
	if rec := trig.do(t, http.MethodPatch, path, fmt.Sprintf(`{"source":"inference_service","deployment_id":%d}`, depID)); rec.Code != http.StatusOK {
		t.Fatalf("switch to inference = %d %s", rec.Code, rec.Body.String())
	}
	row, err := trig.store.AIConfigByID(id)
	if err != nil || row.Source != store.AIConfigSourceInferenceService || row.DeploymentID == nil || *row.DeploymentID != depID || row.Preset != "" || row.BaseURL != "" || row.APIKey != "" || row.Model != "" || row.ProxyMode != "" || row.ProxyURL != "" || row.ImageInput {
		t.Fatalf("cleared internal row = %+v err=%v", row, err)
	}
}

func TestAIConfigSourceSwitchClearsDeploymentAndRequiresExternalFields(t *testing.T) {
	trig := newAIConfigRig(t)
	depID := seedAIChatDeployment(t, trig.store, "internal-chat", `["text"]`, proto.InstRunning, 31002)
	id := trig.create(t, fmt.Sprintf(`{"name":"internal","source":"inference_service","deployment_id":%d}`, depID))
	path := fmt.Sprintf("/api/v1/ai/configs/%d", id)
	if rec := trig.do(t, http.MethodPatch, path, `{"source":"external"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"base_url"`) {
		t.Fatalf("switch without fields = %d %s", rec.Code, rec.Body.String())
	}
	if rec := trig.do(t, http.MethodPatch, path, `{"source":"external","base_url":"https://example.com/v1","model":"m"}`); rec.Code != http.StatusOK {
		t.Fatalf("switch = %d %s", rec.Code, rec.Body.String())
	}
	row, err := trig.store.AIConfigByID(id)
	if err != nil || row.Source != "external" || row.DeploymentID != nil || row.BaseURL == "" || row.Model != "m" {
		t.Fatalf("switched row = %+v err=%v", row, err)
	}
}

func seedAIChatDeployment(t *testing.T, st *store.Store, name, modalities string, state string, port int) uint {
	t.Helper()
	model, err := st.UpsertModel(&store.Model{
		Source: "local", SourceID: "test/" + name, Revision: "main", Name: name,
		Operations: `[ {"type":"openai.chat"} ]`, InputModalities: modalities,
	})
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode(name+"-node", store.HashToken(name+"-token"), name+"-node")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(&store.Deployment{
		TenantID: requestTestTenantID(t, st), Name: name, ModelID: model.ID, NodeID: node.ID, ServedName: name + "-served", State: store.DeployActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInstance(&store.Instance{UUID: name + "-instance", DeploymentID: dep.ID, NodeID: node.ID, State: state, APIPort: port}); err != nil {
		t.Fatal(err)
	}
	return dep.ID
}

func TestAIDeploymentCandidatesFilterCapabilityAndLifecycle(t *testing.T) {
	trig := newAIConfigRig(t)
	awake := seedAIChatDeployment(t, trig.store, "awake", `["text","image"]`, proto.InstRunning, 31101)
	seedAIChatDeployment(t, trig.store, "stopped", `["text"]`, proto.InstStopped, 31102)
	seedAIChatDeployment(t, trig.store, "failed", `["text"]`, proto.InstFailed, 31104)
	noChatModel, err := trig.store.UpsertModel(&store.Model{Source: "local", SourceID: "test/embed", Revision: "main", Name: "embed", Operations: `[{"type":"openai.embeddings"}]`})
	if err != nil {
		t.Fatal(err)
	}
	node, _ := trig.store.RegisterNode("embed-node", store.HashToken("embed-token"), "embed-node")
	noChat, _ := trig.store.CreateDeployment(&store.Deployment{TenantID: trig.tenantID, Name: "embed", ModelID: noChatModel.ID, NodeID: node.ID, ServedName: "embed-served", State: store.DeployActive})
	_, _ = trig.store.CreateInstance(&store.Instance{UUID: "embed-instance", DeploymentID: noChat.ID, NodeID: node.ID, State: proto.InstRunning, APIPort: 31103})

	rec := trig.do(t, http.MethodGet, "/api/v1/ai/deployments", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("candidates = %d %s", rec.Code, rec.Body.String())
	}
	var envelope struct {
		Items []struct {
			DeploymentID    uint     `json:"deployment_id"`
			Name            string   `json:"name"`
			ServedName      string   `json:"served_name"`
			InputModalities []string `json:"input_modalities"`
			Operations      []string `json:"operations"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Items) != 1 || envelope.Items[0].DeploymentID != awake || envelope.Items[0].ServedName != "awake-served" || len(envelope.Items[0].InputModalities) != 2 || len(envelope.Items[0].Operations) != 1 || envelope.Items[0].Operations[0] != "openai.chat" {
		t.Fatalf("candidates = %s", rec.Body.String())
	}
}

func TestAIInferenceServiceSaveRequiresAvailableDeployment(t *testing.T) {
	trig := newAIConfigRig(t)
	for _, state := range []string{proto.InstStarting, proto.InstFailed, proto.InstStopped} {
		dep := seedAIChatDeployment(t, trig.store, state, `["text"]`, state, 31201)
		if rec := trig.do(t, http.MethodPost, "/api/v1/ai/configs", fmt.Sprintf(`{"name":%q,"source":"inference_service","deployment_id":%d}`, state, dep)); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"deployment_id"`) {
			t.Fatalf("%s save = %d %s", state, rec.Code, rec.Body.String())
		}
	}

	model, err := trig.store.UpsertModel(&store.Model{Source: "local", SourceID: "test/sleep", Revision: "main", Name: "sleep", Operations: `[{"type":"openai.chat"}]`})
	if err != nil {
		t.Fatal(err)
	}
	node, err := trig.store.RegisterNode("sleep-node", store.HashToken("sleep-token"), "sleep-node")
	if err != nil {
		t.Fatal(err)
	}
	sleepy, err := trig.store.CreateDeployment(&store.Deployment{TenantID: trig.tenantID, Name: "sleep", ModelID: model.ID, NodeID: node.ID, ServedName: "sleep-served", State: store.DeployActive, Sleepable: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := trig.store.CreateInstance(&store.Instance{UUID: "sleep-instance", DeploymentID: sleepy.ID, NodeID: node.ID, State: proto.InstRunning, APIPort: 31202, SleepLevel: 1}); err != nil {
		t.Fatal(err)
	}
	if rec := trig.do(t, http.MethodPost, "/api/v1/ai/configs", fmt.Sprintf(`{"name":"sleep","source":"inference_service","deployment_id":%d}`, sleepy.ID)); rec.Code != http.StatusCreated {
		t.Fatalf("wakeable sleep save = %d %s", rec.Code, rec.Body.String())
	}

	if err := trig.store.DB().Model(&store.Instance{}).Where("uuid = ?", "sleep-instance").Update("sleep_held", true).Error; err != nil {
		t.Fatal(err)
	}
	if rec := trig.do(t, http.MethodPost, "/api/v1/ai/configs", fmt.Sprintf(`{"name":"held","source":"inference_service","deployment_id":%d}`, sleepy.ID)); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"deployment_id"`) {
		t.Fatalf("held sleep save = %d %s", rec.Code, rec.Body.String())
	}
}

func TestAIInferenceServiceBindingAfterServedNameTakeover(t *testing.T) {
	rig := newAIConfigRig(t)
	rig.router = Router(Deps{Store: rig.store, AuthSigner: rig.signer, AISecretbox: rig.box, AI: &fakeAI{available: true}})
	node, err := rig.store.RegisterNode("assistant-takeover", store.HashToken("assistant-takeover"), "assistant-takeover")
	if err != nil {
		t.Fatal(err)
	}
	grantTestNode(t, rig.store, node)
	if err := rig.store.SetNodeState(node.UUID, store.NodeStateOnline); err != nil {
		t.Fatal(err)
	}
	model, err := rig.store.UpsertModel(&store.Model{TenantID: rig.tenantID, Source: "local", SourceID: "test/assistant-takeover",
		Name: "assistant-takeover", Operations: `[{"type":"openai.chat"}]`})
	if err != nil {
		t.Fatal(err)
	}
	from := makeServing(t, rig.store, node, model, "old-deployment", "old-model-name", 1)
	to := makeServing(t, rig.store, node, model, "target-deployment", "temporary-model-name", 1)
	addConfig := func(dep *store.Deployment) uint {
		return rig.create(t, fmt.Sprintf(`{"name":%q,"source":"inference_service","deployment_id":%d}`, dep.Name, dep.ID))
	}
	fromConfig, toConfig := addConfig(from), addConfig(to)
	assertBinding := func(id uint, dep *store.Deployment, wantName string, available bool) {
		t.Helper()
		rec := rig.do(t, http.MethodGet, "/api/v1/ai/configs", "")
		var rows []dto.AIConfigView
		if err := unmarshalList(rec.Body.Bytes(), &rows); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("config list = %d %s (decode: %v)", rec.Code, rec.Body.String(), err)
		}
		found := false
		for _, row := range rows {
			if row.ID == id {
				found = true
				if row.Source != "inference_service" || row.DeploymentID == nil || *row.DeploymentID != dep.ID ||
					row.DeploymentName != dep.Name || row.DeploymentServedName != wantName {
					t.Fatalf("config %d changed binding or returned stale names: %+v", id, row)
				}
			}
		}
		if !found {
			t.Fatalf("config %d missing from %s", id, rec.Body.String())
		}
		rec = rig.do(t, http.MethodGet, fmt.Sprintf("/api/v1/ai/available?config_id=%d", id), "")
		var got dto.AIAvailability
		if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusOK || err != nil ||
			got.Available != available || got.Source != "inference_service" || got.BackendName != dep.Name {
			t.Fatalf("config %d availability = %d %s (decode: %v)", id, rec.Code, rec.Body.String(), err)
		}
	}
	assertBinding(fromConfig, from, "old-model-name", true)
	assertBinding(toConfig, to, "temporary-model-name", true)
	rec := rig.do(t, http.MethodPost, fmt.Sprintf("/api/v1/deployments/%d/takeover", to.ID),
		fmt.Sprintf(`{"from_deployment_id":%d}`, from.ID))
	if rec.Code != http.StatusOK {
		t.Fatalf("takeover = %d %s", rec.Code, rec.Body.String())
	}
	assertBinding(toConfig, to, "old-model-name", true)
	assertBinding(fromConfig, from, "", false)
}
