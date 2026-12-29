package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/aihelper"
	"aiseed.ai/aiseed/internal/server/proxy"
	"aiseed.ai/aiseed/internal/server/proxy/storeplane"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/pkg/topoparse"
)

func TestAIAskRechecksSavedInternalDeploymentLifecycle(t *testing.T) {
	f := newAIFixture(t, "ai-internal-lifecycle")
	px := proxy.New(storeplane.New(f.st), noServingNetworks{}, nil, nil, 0)
	t.Cleanup(px.Close)
	f.ai.setProxy(px)
	model, err := f.st.UpsertModel(&store.Model{
		TenantID: f.dep.TenantID, Source: "local", SourceID: "assistant-lifecycle", Name: "assistant-lifecycle",
		Operations: `[{"type":"openai.chat"}]`, InputModalities: `["text"]`,
	})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := f.st.CreateDeployment(&store.Deployment{
		TenantID: f.dep.TenantID, NodeID: f.node.ID, Name: "assistant-chat", ServedName: "assistant-chat",
		ModelID: model.ID, State: store.DeployActive, Sleepable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	in, err := f.st.CreateInstance(&store.Instance{
		UUID: "assistant-lifecycle", DeploymentID: dep.ID, NodeID: f.node.ID, State: proto.InstRunning, APIPort: 31205,
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := f.st.CreateAIConfigForTenant(dep.TenantID, &store.AIConfig{
		Name: "internal", Source: store.AIConfigSourceInferenceService, DeploymentID: &dep.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := aihelper.AskRequest{TenantID: dep.TenantID, UserID: 1, ConfigID: cfg.ID, Task: aihelper.TaskAsk, Question: "hi"}
	if prepared, err := f.ai.prepare(req); err != nil || !prepared.internal {
		t.Fatalf("running deployment could not prepare internal chat: %v", err)
	}
	for _, tc := range []struct {
		name       string
		state      string
		sleepLevel int
		sleepHeld  bool
	}{
		{"starting", proto.InstStarting, 0, false},
		{"failed", proto.InstFailed, 0, false},
		{"stopped", proto.InstStopped, 0, false},
		{"held sleep", proto.InstRunning, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := f.st.DB().Model(&store.Instance{}).Where("uuid = ?", in.UUID).Updates(map[string]any{
				"state": tc.state, "sleep_level": tc.sleepLevel, "sleep_held": tc.sleepHeld,
			}).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := f.ai.Ask(context.Background(), req); !errors.Is(err, aihelper.ErrInferenceServiceUnavailable) {
				t.Fatalf("Ask error = %v, want an unavailable deployment", err)
			}
			if events, err := f.ai.AskStream(context.Background(), req); events != nil || !errors.Is(err, aihelper.ErrInferenceServiceUnavailable) {
				t.Fatalf("AskStream events = %v, error = %v, want failure before opening the stream", events, err)
			}
		})
	}
}

func TestAIAskRejectsMissingTenantAndForeignConfiguration(t *testing.T) {
	f := newAIFixture(t, "ai-tenant-admission")
	var calls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()
	other := store.Tenant{Slug: "ai-service-other", Name: "Other", Status: store.TenantStatusActive}
	if err := f.st.DB().Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	foreign, err := f.st.CreateAIConfigForTenant(other.ID, &store.AIConfig{Name: "foreign", BaseURL: upstream.URL, Model: "foreign-model"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		req  aihelper.AskRequest
		want error
	}{
		{"missing tenant", aihelper.AskRequest{Task: aihelper.TaskAsk, Question: "hi"}, store.ErrTenantContextRequired},
		{"foreign config", aihelper.AskRequest{TenantID: f.dep.TenantID, ConfigID: foreign.ID, Task: aihelper.TaskAsk, Question: "hi"}, store.ErrNotFound},
		{"foreign default", aihelper.AskRequest{TenantID: f.dep.TenantID, Task: aihelper.TaskAsk, Question: "hi"}, errNoAI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.ai.Ask(context.Background(), tc.req); !errors.Is(err, tc.want) {
				t.Fatalf("Ask error=%v want=%v", err, tc.want)
			}
			if _, err := f.ai.AskStream(context.Background(), tc.req); !errors.Is(err, tc.want) {
				t.Fatalf("AskStream error=%v want=%v", err, tc.want)
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatalf("unauthorized request reached upstream %d times", calls.Load())
	}
}

func TestAIRejectsForeignSubjectsBeforeSendingContextToModel(t *testing.T) {
	f := newAIFixture(t, "ai-tenant-subjects")
	other := store.Tenant{Slug: "ai-subject-other", Name: "Other", Status: store.TenantStatusActive}
	if err := f.st.DB().Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	model, err := f.st.UpsertModel(&store.Model{TenantID: other.ID, Source: "local", SourceID: "private-model", Name: "private-model"})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := f.st.CreateDeployment(&store.Deployment{TenantID: other.ID, Name: "private-deployment", ModelID: model.ID})
	if err != nil {
		t.Fatal(err)
	}
	in, err := f.st.CreateInstance(&store.Instance{UUID: "private-instance", DeploymentID: dep.ID, NodeID: f.node.ID, State: proto.InstFailed, Message: "private-failure"})
	if err != nil {
		t.Fatal(err)
	}
	llm := &scriptedLLM{}
	f.configureLLM(t, llm)
	for _, subject := range []struct {
		name, task string
		target     aihelper.Target
	}{
		{"instance", aihelper.TaskInstanceDiagnose, aihelper.Target{InstanceUUID: in.UUID}},
		{"model", aihelper.TaskModelFit, aihelper.Target{ModelID: model.ID}},
		{"deployment", aihelper.TaskDeploymentUnscheduled, aihelper.Target{DeploymentID: dep.ID}},
		// A free question about a subject must use the same ownership checks.
		{"ask instance", aihelper.TaskAsk, aihelper.Target{InstanceUUID: in.UUID}},
		{"ask model", aihelper.TaskAsk, aihelper.Target{ModelID: model.ID}},
		{"ask deployment", aihelper.TaskAsk, aihelper.Target{DeploymentID: dep.ID}},
	} {
		t.Run(subject.name, func(t *testing.T) {
			req := aihelper.AskRequest{TenantID: f.dep.TenantID, Task: subject.task, Target: subject.target, Question: "explain"}
			if _, err := f.ai.Ask(context.Background(), req); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("Ask=%v", err)
			}
			if _, err := f.ai.AskStream(context.Background(), req); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("AskStream=%v", err)
			}
		})
	}
	if _, err := f.ai.InstanceFindings(f.dep.TenantID, in.UUID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign findings=%v", err)
	}
	if _, err := f.ai.ModelFit(f.dep.TenantID, model.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign fit=%v", err)
	}
	llm.mu.Lock()
	defer llm.mu.Unlock()
	if len(llm.reqs) != 0 {
		t.Fatalf("foreign context reached model in %d requests", len(llm.reqs))
	}
}

type tenantAPIReader struct {
	*recordingAPI
	tenantID uint
}

func (r tenantAPIReader) TenantID() uint { return r.tenantID }

func TestAISharedNodeContextAndToolsRespectTenantAndCurrentGrants(t *testing.T) {
	f := newAIFixture(t, "ai-shared-context")
	own := f.instance(t, "own-shared-instance", proto.InstRunning, "own-message", nil)
	other := store.Tenant{Slug: "ai-shared-other", Name: "Other", Status: store.TenantStatusActive}
	if err := f.st.DB().Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	dep, err := f.st.CreateDeployment(&store.Deployment{TenantID: other.ID, Name: "foreign-shared-deployment"})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := f.st.CreateInstance(&store.Instance{UUID: "foreign-shared-instance", DeploymentID: dep.ID, NodeID: f.node.ID, State: proto.InstFailed, Message: "foreign-private-message"})
	if err != nil {
		t.Fatal(err)
	}
	var card store.GPU
	for i, name := range []string{"own-granted-card", "foreign-private-card"} {
		row := store.GPU{NodeID: f.node.ID, Index: i, Vendor: "nvidia", Name: name, MemoryTotal: 80 << 30}
		if err := f.st.DB().Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			card = row
		}
	}
	topo := topoparse.Topology{GPUs: []topoparse.GPU{{Index: 0}, {Index: 1}}, FastCliques: [][]int{{0, 1}}}
	raw, _ := json.Marshal(topo)
	if err := f.st.DB().Model(&store.Node{}).Where("id = ?", f.node.ID).Update("topo_json", string(raw)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.GrantTenantResource(f.dep.TenantID, card.ID, 0, store.ResourceTypeGPU, []string{store.GrantActionRead}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	llm := &scriptedLLM{turns: []string{finalTurn}}
	f.configureLLM(t, llm)
	if _, err := f.ai.Ask(context.Background(), aihelper.AskRequest{TenantID: f.dep.TenantID, Task: aihelper.TaskNodeHealth, Target: aihelper.Target{NodeUUID: f.node.UUID}}); err != nil {
		t.Fatal(err)
	}
	llm.mu.Lock()
	sent, err := json.Marshal(llm.reqs)
	llm.mu.Unlock()
	if err != nil || !strings.Contains(string(sent), own.UUID) || !strings.Contains(string(sent), card.Name) || strings.Contains(string(sent), "foreign-private") || strings.Contains(string(sent), foreign.UUID) {
		t.Fatalf("model context=%s err=%v", sent, err)
	}
	env := f.ai.ToolEnv(tenantAPIReader{recordingAPI: &recordingAPI{}, tenantID: f.dep.TenantID})
	view, err := env.GPUTopology(f.node.UUID)
	if err != nil {
		t.Fatal(err)
	}
	projected := view.(*topoparse.Topology)
	if len(projected.GPUs) != 1 || projected.GPUs[0].Index != 0 {
		t.Fatalf("tool topology=%+v", projected)
	}
	if _, err := env.CompareWithHealthyReplica(foreign.UUID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign tool instance=%v", err)
	}
	if _, err := env.CompareWithHealthyReplica(own.UUID); err != nil {
		t.Fatalf("own tool instance=%v", err)
	}
	if err := f.st.RevokeTenantResource(f.dep.TenantID, card.ID, store.ResourceTypeGPU); err != nil {
		t.Fatal(err)
	}
	view, err = env.GPUTopology(f.node.UUID)
	if err != nil || len(view.(*topoparse.Topology).GPUs) != 0 {
		t.Fatalf("revoked device tool topology=%+v err=%v", view, err)
	}
	if err := f.st.RevokeTenantResource(f.dep.TenantID, f.node.ID, store.ResourceTypeNode); err != nil {
		t.Fatal(err)
	}
	if _, err := env.GPUTopology(f.node.UUID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("revoked node tool=%v", err)
	}
	if _, err := f.ai.nodeContext(f.dep.TenantID, f.node.UUID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("revoked node seed=%v", err)
	}
	if _, err := f.ai.ToolEnv(&recordingAPI{}).GPUTopology(f.node.UUID); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Fatalf("unscoped MCP tool=%v", err)
	}
}
