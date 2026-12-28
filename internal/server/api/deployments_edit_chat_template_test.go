package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/deploy"
	"aiseed.ai/aiseed/internal/server/parallelism"
	"aiseed.ai/aiseed/internal/server/planning"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestEditChatTemplateSnapshotAfterEntrypointChange(t *testing.T) {
	st, err := store.Open("file:edit_chat_snapshot?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	launchConfigNode(t, st, "review-node")
	h := &apiHandlers{d: Deps{Store: st}}
	const flag, key = deploy.ChatTemplateKwargsFlag, deploy.ChatTemplateKwargsKey
	const dotted = flag + ".enable_thinking=true"
	const value = `{"enable_thinking":true,"scale":-1e-2}`
	const ops = `[{"type":"openai.chat"}]`
	const repo = "acme/review-chat"
	spec := store.InferenceSpecRow{
		Name: "chat", Scenario: "balanced", Engine: "vllm", Image: "vllm/vllm-openai:v0.30.0", Quantization: "bf16", WeightBytes: 4 << 30,
		WeightSources: `[{"provider":"huggingface","repo_id":"acme/review-chat"}]`,
		GPUs:          `{"vendor":"nvidia","cc":">=9.0"}`, Entrypoint: `["/custom-entrypoint"]`,
		Args: `["--load-format","safetensors","--default-chat-template-kwargs.enable_thinking=true","--default-chat-template-kwargs.scale","-1e-2"]`, APIContract: `{"operations":` + ops + `}`,
	}
	if err := st.ReconcileInferenceCatalog([]store.InferenceModel{{ModelID: repo, DisplayTitle: "Chat review", Source: "upstream", Specs: []store.InferenceSpecRow{spec}}}); err != nil {
		t.Fatal(err)
	}
	template, err := st.InferenceModelByModelID(repo)
	if err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: repo, Revision: "main", Name: repo, WeightBytes: 4 << 30, Operations: ops})
	if err != nil {
		t.Fatal(err)
	}
	req := dto.DeployRequest{Name: "review-chat", Engine: "vllm", ModelID: model.ID, TemplateID: template.ID, TemplateSpecSource: "upstream", TemplateSpecName: spec.Name, NodeUUID: "review-node"}
	asJSON := func(v any) string {
		t.Helper()
		body, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	rec := httptest.NewRecorder()
	h.createDeployment(rec, httptest.NewRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(asJSON(req))))
	var created dto.Deployment
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	draft, _ := getDraft(t, h, created.ID)
	if draft.Deployment.QuickParams[key] != nil {
		t.Fatalf("initial quick params: %v", draft.Deployment.QuickParams)
	}
	preview := func(d dto.DeploymentDraft) dto.EvaluateResponse {
		t.Helper()
		return evaluatePD(t, h, asJSON(dto.EvaluateRequest{DeployRequest: d.Deployment, DeploymentID: created.ID}))
	}
	save := func(d dto.DeploymentDraft) dto.DeploymentDraft {
		t.Helper()
		status, body := putEdit(t, h, created.ID, dto.DeploymentEditRequest{BaseRevision: d.Revision, Deployment: d.Deployment}, false)
		if status != http.StatusOK {
			t.Fatalf("save: %d %s", status, body)
		}
		saved, _ := getDraft(t, h, created.ID)
		return saved
	}

	checkArgv := func(argv []string, want string, keepDotted bool) {
		t.Helper()
		got, found := flagValue(argv, flag)
		if got != want || found != (want != "") || countFlag(argv, flag) > 1 || slices.Contains(argv, dotted) != keepDotted {
			t.Fatalf("chat template argv = %v, want %q (dotted=%t)", argv, want, keepDotted)
		}
		if got, _ := flagValue(argv, "--load-format"); got != "safetensors" {
			t.Fatalf("unrelated template arg changed: %v", argv)
		}
	}
	node, err := st.NodeWithGPUs("review-node")
	if err != nil {
		t.Fatal(err)
	}
	checkStored := func(want string, keepDotted bool) *store.Deployment {
		t.Helper()
		row, err := st.GetDeployment(created.ID)
		if err != nil {
			t.Fatal(err)
		}
		reqs, err := st.DeploymentRequirements(row.ID)
		if err != nil {
			t.Fatal(err)
		}
		launch, snapshot, _, err := planning.DeploymentLaunch(row, reqs, node, model, nil)
		if err != nil {
			t.Fatal(err)
		}
		wantArgs := []string{"--load-format", "safetensors"}
		if keepDotted {
			wantArgs = append(wantArgs, dotted, flag+".scale", "-1e-2")
		}
		if !slices.Equal(snapshot.ExtraArgs, wantArgs) {
			t.Errorf("snapshot args = %v, want %v", snapshot.ExtraArgs, wantArgs)
		}
		plan, err := planning.ResolveAllocatedLaunch(launch, []int{0}, 1, parallelism.Spec{TP: 1, PP: 1}, 8000, nil, model.WeightBytes, false)
		if err != nil {
			t.Fatal(err)
		}
		checkArgv(append(plan.Resolved.Entrypoint, plan.Resolved.Argv...), want, keepDotted)
		return row
	}
	checkPreview := func(d dto.DeploymentDraft, want string) {
		t.Helper()
		p := preview(d)
		if !p.OK {
			t.Fatalf("preview errors: %v", p.Errors)
		}
		checkArgv(append(p.Entrypoint, p.Argv...), want, false)
	}

	original := checkStored("", true)
	spec.Entrypoint = `["vllm","serve"]`
	if err := st.ReconcileInferenceCatalog([]store.InferenceModel{{ModelID: repo, DisplayTitle: "Chat review", Source: "upstream", Specs: []store.InferenceSpecRow{spec}}}); err != nil {
		t.Fatal(err)
	}
	draft.Deployment.StartTimeoutSec = 60
	if p := preview(draft); !p.OK {
		t.Fatalf("preview after catalog entrypoint change: %v", p.Errors)
	} else {
		checkArgv(append(p.Entrypoint, p.Argv...), "", true)
	}
	conflict := draft
	conflict.Deployment.QuickParams = dto.DeployQuickParams{key: value}
	if p := preview(conflict); p.OK || len(p.Errors) != 1 || p.Errors[0].Field != key ||
		p.Errors[0].Code != ErrorLaunchConfigConflict || p.Errors[0].Params["flag"] != flag+".enable_thinking" ||
		p.Errors[0].Params["source"] != "template_args" || p.Errors[0].Params["reason"] != "raw_chat_template_arg" {
		t.Fatalf("expected a chat template conflict attributed to the saved inference template: %+v", p.Errors)
	}
	draft = save(draft)
	checkStored("", true)
	draft.Deployment.ContainerOverrides = map[string]any{"entrypoint_display": `["vllm","serve"]`}
	checkPreview(draft, value)
	draft = save(draft)
	if draft.Deployment.QuickParams[key] != value {
		t.Fatalf("value not saved in quick params: %v", draft.Deployment.QuickParams)
	}
	checkStored(value, false)
	delete(draft.Deployment.QuickParams, key)
	draft.Deployment.QuickParamsUnset = []string{key}
	checkPreview(draft, "")
	cleared := save(draft)
	clearedRow := checkStored("", false)
	checkPreview(cleared, "")

	// A previous edit could clear quick_params while leaving the snapshot
	// argument behind. Clearing again must still register a change and save.
	if err := st.UpdateDeploymentLaunchConfig(created.ID, clearedRow.QuickParams, clearedRow.ExtraArgs, original.CatalogSelectionSnapshot); err != nil {
		t.Fatal(err)
	}
	draft, _ = getDraft(t, h, created.ID)
	checkPreview(draft, value)
	draft.Deployment.QuickParamsUnset = []string{key}
	status, body := putEdit(t, h, created.ID, dto.DeploymentEditRequest{BaseRevision: draft.Revision, Deployment: draft.Deployment}, true)
	if status != http.StatusOK {
		t.Fatalf("dry run: %d %s", status, body)
	}
	changes := decodePlan(t, body).Changes
	if !slices.ContainsFunc(changes, func(change dto.DeploymentChange) bool {
		return change.Field == "quick_params."+key && change.From == value && change.To == ""
	}) {
		t.Fatalf("dry run did not report clearing the snapshot value: %v", changes)
	}
	checkStored("", true)
	cleared = save(draft)
	checkStored("", false)
	checkPreview(cleared, "")
}

func TestHiddenChatTemplatePreservesCloneAndEditArgs(t *testing.T) {
	storeDB, err := store.Open("file:review_chat_projections?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storeDB.Close() })
	launchConfigNode(t, storeDB, "hidden-chat-projection-node")
	h := &apiHandlers{d: Deps{Store: storeDB}}
	model, err := storeDB.UpsertModel(&store.Model{Name: "acme/nochat", Source: "huggingface", SourceID: "acme/nochat", Revision: "main", WeightBytes: 4 << 30, Operations: `[]`})
	if err != nil {
		t.Fatal(err)
	}
	const key = "default_chat_template_kwargs"
	const flag = "--default-chat-template-kwargs"
	const val = `{"enable_thinking":true}`
	const eager = "--enforce-eager"
	input := dto.DeployRequest{Name: "hidden-chat-projection", ModelID: model.ID, Engine: "vllm", Image: "vllm/vllm-openai:v0.30.0", NodeUUID: "hidden-chat-projection-node", ExtraArgs: flag + " '" + val + "'"}
	encode := func(body any) string {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	rec := httptest.NewRecorder()
	h.createDeployment(rec, httptest.NewRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(encode(input))))
	var created dto.Deployment
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || rec.Code != http.StatusCreated || created.QuickParams[key] != val {
		t.Fatalf("create with handwritten option: %d %s (%v)", rec.Code, rec.Body, err)
	}
	draft, _ := getDraft(t, h, created.ID)
	if draft.Deployment.QuickParams[key] != val || draft.Deployment.ExtraArgs != "" {
		t.Fatalf("expected structured value in the draft: %+v", draft.Deployment)
	}

	t.Run("clone draft preserves the saved option", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/deployments/draft?mode=clone", nil)
		h.getDeploymentDraft(rec, withID(req, created.ID))
		var clone dto.DeploymentDraft
		if err := json.Unmarshal(rec.Body.Bytes(), &clone); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("clone draft: %d %s (%v)", rec.Code, rec.Body, err)
		}
		input := clone.Deployment
		if _, hasField := input.QuickParams[key]; hasField || input.ExtraArgs != flag+" '"+val+"'" {
			t.Fatalf("clone draft did not expose the saved argument: %+v", input)
		}
		input.Name, input.ServedName = "hidden-chat-copy", "hidden-chat-copy"
		p := evaluatePD(t, h, encode(dto.EvaluateRequest{DeployRequest: input}))
		argv := append(p.Entrypoint, p.Argv...)
		if value, _ := flagValue(argv, flag); !p.OK || p.ChatTemplateKwargs != nil ||
			p.FormValues["extra_args"] != input.ExtraArgs || countFlag(argv, flag) != 1 || value != val {
			t.Fatalf("copy did not retain the saved option in its preview: %+v", p)
		}
		rec = httptest.NewRecorder()
		h.createDeployment(rec, httptest.NewRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(encode(input))))
		var copy dto.Deployment
		if err := json.Unmarshal(rec.Body.Bytes(), &copy); err != nil || rec.Code != http.StatusCreated || copy.QuickParams[key] != val {
			t.Fatalf("copy did not store its argument: %d %s (%v)", rec.Code, rec.Body, err)
		}
	})
	t.Run("edit projection keeps other custom options", func(t *testing.T) {
		req := draft.Deployment
		req.ExtraArgs = eager
		preview := func() dto.EvaluateResponse {
			t.Helper()
			return evaluatePD(t, h, encode(dto.EvaluateRequest{DeployRequest: req, DeploymentID: created.ID}))
		}
		p := preview()
		extra, _ := p.FormValues["extra_args"].(string)
		shown, exists := p.FormValues[key]
		if !p.OK || !exists || shown != nil || !strings.Contains(extra, flag) || !strings.Contains(extra, eager) ||
			countFlag(append(p.Entrypoint, p.Argv...), eager) != 1 || p.ChatTemplateKwargs != nil {
			t.Fatalf("projection dropped other arguments or failed to clear the hidden field: %+v", p)
		}
		// Mirror the edit hook: only apply the hidden-field projection.
		req.QuickParams = dto.DeployQuickParams{}
		for name, value := range draft.Deployment.QuickParams {
			if name != key {
				req.QuickParams[name] = value
			}
		}
		req.QuickParamsUnset = []string{key}
		req.ExtraArgs = extra
		p = preview()
		argv := append(p.Entrypoint, p.Argv...)
		if !p.OK || countFlag(argv, eager) != 1 || countFlag(argv, flag) != 1 {
			t.Fatalf("projected edit no longer previews both parameters: %+v", p)
		}
		status, body := putEdit(t, h, created.ID, dto.DeploymentEditRequest{BaseRevision: draft.Revision, Deployment: req}, false)
		if status != http.StatusOK {
			t.Fatalf("save: %d %s", status, body)
		}
		saved, _ := getDraft(t, h, created.ID)
		if saved.Deployment.QuickParams[key] != val || saved.Deployment.QuickParams["enforce_eager"] != true {
			t.Fatalf("edit did not save both configuration values: %+v", saved.Deployment)
		}
	})
}
