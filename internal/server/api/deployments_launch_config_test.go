package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

// ADR 0020 acceptance: what the form shows, what admission enforces, what the
// engine receives and what the deployment stores are one value.

func launchConfigNode(t *testing.T, st *store.Store, uuid string) {
	t.Helper()
	node, err := st.RegisterNode(uuid, store.HashToken("token"), uuid)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateNodeStatus(uuid, proto.NodeStatus{
		Sys:  proto.SysInfo{Hostname: uuid, Arch: "amd64", GPUVendor: "nvidia", Framework: "cuda", FrameworkVersion: "13.0"},
		GPUs: []proto.GPUInfo{{Index: 0, Name: "NVIDIA H100", Vendor: "nvidia", ArchID: "sm_90", ComputeCapability: "9.0", MemoryTotalBytes: 80 << 30, Healthy: true}},
	}); err != nil {
		t.Fatal(err)
	}
	// Nodes are platform resources. The fixture grants the bootstrap tenant
	// access explicitly so API tests exercise the same tenant-scoped path as a
	// real post-enrollment grant (ADR 0103).
	tenant, err := st.DefaultTenant()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantTenantResource(tenant.ID, node.ID, 0, store.ResourceTypeNode, []string{
		store.GrantActionRead,
		store.GrantActionUse,
		store.GrantActionManage,
		store.GrantActionTerminal,
	}, time.Time{}, nil); err != nil {
		t.Fatal(err)
	}
}

func breakdownNumber(t *testing.T, breakdown any, key string) float64 {
	t.Helper()
	raw, err := json.Marshal(breakdown)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	value, ok := decoded[key].(float64)
	if !ok {
		t.Fatalf("breakdown[%s]=%v (%T), want a number; breakdown=%s", key, decoded[key], decoded[key], raw)
	}
	return value
}

func countFlag(argv []string, flag string) int {
	count := 0
	for _, token := range argv {
		if token == flag || strings.HasPrefix(token, flag+"=") {
			count++
		}
	}
	return count
}

func flagValue(argv []string, flag string) (string, bool) {
	for i, token := range argv {
		if token == flag && i+1 < len(argv) {
			return argv[i+1], true
		}
		if strings.HasPrefix(token, flag+"=") {
			return strings.TrimPrefix(token, flag+"="), true
		}
	}
	return "", false
}

func TestEvaluateAndCreateMaterializeLaunchConfig(t *testing.T) {
	st, err := store.Open("file:launch_config_materialize?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "org/qwen", Revision: "main", Name: "org/qwen", WeightBytes: 4 << 30})
	if err != nil {
		t.Fatal(err)
	}
	launchConfigNode(t, st, "lc-node")
	handler := &apiHandlers{d: Deps{Store: st}}

	t.Run("nothing stated: no flag, no stored value, estimate resolves the engine default", func(t *testing.T) {
		body := fmt.Sprintf(`{"name":"lc","served_name":"lc","model_id":%d,"node_uuid":"lc-node","engine":"vllm","image":"vllm/vllm-openai:latest","quick_params":{"max_model_len":4096}}`, model.ID)
		evaluation := httptest.NewRecorder()
		handler.evaluate(evaluation, tenantHTTPRequest(http.MethodPost, "/api/v1/evaluate", strings.NewReader(body)))
		if evaluation.Code != http.StatusOK {
			t.Fatalf("evaluate=%d: %s", evaluation.Code, evaluation.Body.String())
		}
		var preview dto.EvaluateResponse
		if err := json.Unmarshal(evaluation.Body.Bytes(), &preview); err != nil {
			t.Fatal(err)
		}
		if !preview.OK {
			t.Fatalf("preview not OK: %s", evaluation.Body.String())
		}
		argv := append(append([]string(nil), preview.Entrypoint...), preview.Argv...)
		// The dictionary's default utilization is what an untouched form's
		// slider showed, so it reaches the engine; the enum defaults are
		// no-ops the adapter does not spell.
		if countFlag(argv, "--gpu-memory-utilization") != 1 {
			t.Fatalf("the dictionary's default utilization must reach the engine exactly once: %v", argv)
		}
		if countFlag(argv, "--dtype") != 0 {
			t.Fatalf("a dtype nobody stated must not reach the engine: %v", argv)
		}
		// The estimate still needs a number, and takes the engine's own default
		// from the dictionary - the same value the engine will run at.
		if got := breakdownNumber(t, preview.Breakdown, "gpu_memory_utilization"); got != 0.9 {
			t.Fatalf("breakdown util=%v, want vLLM's own default 0.9", got)
		}
		if fmt.Sprint(preview.EffectiveParams["gpu_memory_utilization"]) != "0.9" {
			t.Fatalf("effective_params must report the defaulted configuration: %v", preview.EffectiveParams)
		}
		if fmt.Sprint(preview.EffectiveParams["dtype"]) != "auto" {
			t.Fatalf("effective_params must carry the dictionary's enum defaults: %v", preview.EffectiveParams)
		}

		created := httptest.NewRecorder()
		handler.createDeployment(created, tenantHTTPRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(body)))
		if created.Code != http.StatusCreated {
			t.Fatalf("create=%d: %s", created.Code, created.Body.String())
		}
		var deployment dto.Deployment
		if err := json.Unmarshal(created.Body.Bytes(), &deployment); err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(deployment.QuickParams["gpu_memory_utilization"]) != "0.9" {
			t.Fatalf("stored quick_params must hold the defaulted configuration: %v", deployment.QuickParams)
		}
		if fmt.Sprint(deployment.QuickParams["dtype"]) != "auto" {
			t.Fatalf("stored quick_params carries the dictionary's defaults: %v", deployment.QuickParams)
		}
		if fmt.Sprint(deployment.QuickParams["max_model_len"]) != "4096" {
			t.Fatalf("stored quick_params must hold what was stated: %v", deployment.QuickParams)
		}
		if deployment.ExtraArgs != "" {
			t.Fatalf("no residual was submitted, extra_args=%q", deployment.ExtraArgs)
		}
	})

	t.Run("utilization stated: injected flag, breakdown and stored config agree", func(t *testing.T) {
		body := fmt.Sprintf(`{"name":"lc-stated","served_name":"lc-stated","model_id":%d,"node_uuid":"lc-node","engine":"vllm","image":"vllm/vllm-openai:latest","quick_params":{"max_model_len":4096,"gpu_memory_utilization":0.9}}`, model.ID)
		evaluation := httptest.NewRecorder()
		handler.evaluate(evaluation, tenantHTTPRequest(http.MethodPost, "/api/v1/evaluate", strings.NewReader(body)))
		if evaluation.Code != http.StatusOK {
			t.Fatalf("evaluate=%d: %s", evaluation.Code, evaluation.Body.String())
		}
		var preview dto.EvaluateResponse
		if err := json.Unmarshal(evaluation.Body.Bytes(), &preview); err != nil {
			t.Fatal(err)
		}
		argv := append(append([]string(nil), preview.Entrypoint...), preview.Argv...)
		if countFlag(argv, "--gpu-memory-utilization") != 1 || !strings.Contains(strings.Join(argv, " "), "--gpu-memory-utilization 0.9") {
			t.Fatalf("argv must carry exactly one explicit utilization: %v", argv)
		}
		if got := breakdownNumber(t, preview.Breakdown, "gpu_memory_utilization"); got != 0.9 {
			t.Fatalf("breakdown util=%v, want the stated 0.9", got)
		}
		if fmt.Sprint(preview.EffectiveParams["gpu_memory_utilization"]) != "0.9" {
			t.Fatalf("effective_params must expose the stated configuration: %v", preview.EffectiveParams)
		}

		created := httptest.NewRecorder()
		handler.createDeployment(created, tenantHTTPRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(body)))
		if created.Code != http.StatusCreated {
			t.Fatalf("create=%d: %s", created.Code, created.Body.String())
		}
		var deployment dto.Deployment
		if err := json.Unmarshal(created.Body.Bytes(), &deployment); err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(deployment.QuickParams["gpu_memory_utilization"]) != "0.9" || fmt.Sprint(deployment.QuickParams["max_model_len"]) != "4096" {
			t.Fatalf("stored quick_params must be what the request stated: %v", deployment.QuickParams)
		}
	})

	t.Run("field and extra_args disagree: field error on evaluate, 400 on create", func(t *testing.T) {
		body := fmt.Sprintf(`{"name":"lc-conflict","served_name":"lc-conflict","model_id":%d,"node_uuid":"lc-node","engine":"vllm","image":"vllm/vllm-openai:latest","quick_params":{"max_model_len":4096},"extra_args":"--max-model-len 8192"}`, model.ID)
		for name, call := range map[string]func(http.ResponseWriter, *http.Request){"evaluate": handler.evaluate, "create": handler.createDeployment} {
			rec := httptest.NewRecorder()
			call(rec, tenantHTTPRequest(http.MethodPost, "/api/v1/"+name, strings.NewReader(body)))
			text := rec.Body.String()
			if name == "evaluate" {
				// The conflict belongs to the key's control: evaluation answers
				// 200/ok=false and the error names both values.
				if rec.Code != http.StatusOK {
					t.Fatalf("%s=%d, want 200: %s", name, rec.Code, text)
				}
				var evaluated struct {
					OK     bool             `json:"ok"`
					Errors []dto.FieldError `json:"errors"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &evaluated); err != nil {
					t.Fatal(err)
				}
				if evaluated.OK || len(evaluated.Errors) != 1 || evaluated.Errors[0].Field != "max_model_len" || evaluated.Errors[0].Code != ErrorLaunchConfigConflict {
					t.Fatalf("%s field errors=%+v", name, evaluated.Errors)
				}
				params := evaluated.Errors[0].Params
				if fmt.Sprint(params["field_value"]) != "4096" || fmt.Sprint(params["extra_value"]) != "8192" {
					t.Fatalf("%s error must carry both values: %v", name, params)
				}
				continue
			}
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s=%d, want 400: %s", name, rec.Code, text)
			}
			if !strings.Contains(text, ErrorLaunchConfigConflict) || !strings.Contains(text, "4096") || !strings.Contains(text, "8192") {
				t.Fatalf("%s error must name the code and both values: %s", name, text)
			}
		}
	})

	t.Run("dictionary flag in extra_args moves into the field and is echoed", func(t *testing.T) {
		body := fmt.Sprintf(`{"name":"lc-moved","served_name":"lc-moved","model_id":%d,"node_uuid":"lc-node","engine":"vllm","image":"vllm/vllm-openai:latest","quick_params":{},"extra_args":"--max-model-len 8192 --foo"}`, model.ID)
		evaluation := httptest.NewRecorder()
		handler.evaluate(evaluation, tenantHTTPRequest(http.MethodPost, "/api/v1/evaluate", strings.NewReader(body)))
		if evaluation.Code != http.StatusOK {
			t.Fatalf("evaluate=%d: %s", evaluation.Code, evaluation.Body.String())
		}
		var preview dto.EvaluateResponse
		if err := json.Unmarshal(evaluation.Body.Bytes(), &preview); err != nil {
			t.Fatal(err)
		}
		if len(preview.Moved) != 1 || preview.Moved[0].Key != "max_model_len" || preview.Moved[0].Flag != "--max-model-len" || fmt.Sprint(preview.Moved[0].Value) != "8192" {
			t.Fatalf("moved=%+v, want max_model_len 8192", preview.Moved)
		}
		if fmt.Sprint(preview.EffectiveParams["max_model_len"]) != "8192" {
			t.Fatalf("effective_params must carry the moved value: %v", preview.EffectiveParams)
		}
		argv := append(append([]string(nil), preview.Entrypoint...), preview.Argv...)
		if countFlag(argv, "--max-model-len") != 1 || countFlag(argv, "--foo") != 1 {
			t.Fatalf("moved flag emitted once and residual kept: %v", argv)
		}
		created := httptest.NewRecorder()
		handler.createDeployment(created, tenantHTTPRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(body)))
		if created.Code != http.StatusCreated {
			t.Fatalf("create=%d: %s", created.Code, created.Body.String())
		}
		var deployment dto.Deployment
		if err := json.Unmarshal(created.Body.Bytes(), &deployment); err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(deployment.QuickParams["max_model_len"]) != "8192" || strings.TrimSpace(deployment.ExtraArgs) != "--foo" {
			t.Fatalf("stored config=%v extra_args=%q; want max_model_len 8192 and residual --foo", deployment.QuickParams, deployment.ExtraArgs)
		}
	})

	t.Run("JSON flag in extra_args: double-quoted loses its quotes and is refused, single-quoted is stored", func(t *testing.T) {
		request := func(extra string) string {
			encoded, err := json.Marshal(extra)
			if err != nil {
				t.Fatal(err)
			}
			return fmt.Sprintf(`{"name":"lc-json","served_name":"lc-json","model_id":%d,"node_uuid":"lc-node","engine":"vllm","image":"vllm/vllm-openai:latest","quick_params":{},"extra_args":%s}`, model.ID, encoded)
		}
		bad := request(`--compilation-config {"cudagraph_mode":"FULL_DECODE_ONLY"}`)
		for name, call := range map[string]func(http.ResponseWriter, *http.Request){"evaluate": handler.evaluate, "create": handler.createDeployment} {
			rec := httptest.NewRecorder()
			call(rec, tenantHTTPRequest(http.MethodPost, "/api/v1/"+name, strings.NewReader(bad)))
			if name == "evaluate" {
				var evaluated struct {
					OK     bool             `json:"ok"`
					Errors []dto.FieldError `json:"errors"`
				}
				if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &evaluated) != nil || evaluated.OK || len(evaluated.Errors) != 1 {
					t.Fatalf("evaluate=%d: %s", rec.Code, rec.Body.String())
				}
				got := evaluated.Errors[0]
				if got.Field != "extra_args" || got.Code != ErrorExtraArgsJSONInvalid || got.Params["flag"] != "--compilation-config" || got.Params["value"] != "{cudagraph_mode:FULL_DECODE_ONLY}" {
					t.Fatalf("evaluate error = %+v", got)
				}
				continue
			}
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"`+ErrorExtraArgsJSONInvalid+`"`) || !strings.Contains(rec.Body.String(), "--compilation-config") {
				t.Fatalf("create=%d, want 400 %s: %s", rec.Code, ErrorExtraArgsJSONInvalid, rec.Body.String())
			}
		}
		good := request(`--compilation-config '{"cudagraph_mode":"FULL_DECODE_ONLY"}'`)
		created := httptest.NewRecorder()
		handler.createDeployment(created, tenantHTTPRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(good)))
		if created.Code != http.StatusCreated {
			t.Fatalf("create with single-quoted JSON=%d: %s", created.Code, created.Body.String())
		}
	})
}

func TestSpeculativeRequestMaterializesToEngineArgvAndStoredLaunchConfig(t *testing.T) {
	st, err := store.Open("file:speculative_launch_config?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "org/speculative-target", Revision: "main", Name: "org/speculative-target", WeightBytes: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	launchConfigNode(t, st, "speculative-node")
	handler := &apiHandlers{d: Deps{Store: st}}

	for _, tc := range []struct {
		name        string
		engine      string
		quickParams string
		assertArgv  func(*testing.T, []string)
	}{
		{
			name:        "vllm composite speculative config",
			engine:      "vllm",
			quickParams: `{"speculative_algorithm":"draft_model","speculative_draft_model":"/models/draft-vllm","speculative_tokens":5}`,
			assertArgv: func(t *testing.T, argv []string) {
				t.Helper()
				if countFlag(argv, "--speculative-config") != 1 {
					t.Fatalf("argv must contain one composite speculative config: %v", argv)
				}
				raw, ok := flagValue(argv, "--speculative-config")
				if !ok {
					t.Fatalf("missing --speculative-config value: %v", argv)
				}
				var config map[string]any
				if err := json.Unmarshal([]byte(raw), &config); err != nil {
					t.Fatalf("invalid --speculative-config JSON %q: %v", raw, err)
				}
				want := map[string]any{"method": "draft_model", "model": "/models/draft-vllm", "num_speculative_tokens": float64(5)}
				if !reflect.DeepEqual(config, want) {
					t.Fatalf("speculative config=%#v, want %#v", config, want)
				}
			},
		},
		{
			name:        "sglang independent speculative flags",
			engine:      "sglang",
			quickParams: `{"speculative_algorithm":"EAGLE3","speculative_draft_model":"/models/draft-sglang","speculative_tokens":7,"speculative_num_steps":3,"speculative_eagle_top_k":4}`,
			assertArgv: func(t *testing.T, argv []string) {
				t.Helper()
				for flag, want := range map[string]string{
					"--speculative-algorithm":        "EAGLE3",
					"--speculative-draft-model-path": "/models/draft-sglang",
					"--speculative-num-draft-tokens": "7",
					"--speculative-num-steps":        "3",
					"--speculative-eagle-topk":       "4",
				} {
					if got, ok := flagValue(argv, flag); !ok || got != want || countFlag(argv, flag) != 1 {
						t.Errorf("%s=%q present=%v count=%d, want %q exactly once; argv=%v", flag, got, ok, countFlag(argv, flag), want, argv)
					}
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"name":%q,"served_name":%q,"model_id":%d,"node_uuid":"speculative-node","engine":%q,"image":"runner:test","quick_params":%s}`, "speculative-"+tc.engine, "speculative-"+tc.engine, model.ID, tc.engine, tc.quickParams)
			evaluation := httptest.NewRecorder()
			handler.evaluate(evaluation, tenantHTTPRequest(http.MethodPost, "/api/v1/evaluate", strings.NewReader(body)))
			if evaluation.Code != http.StatusOK {
				t.Fatalf("evaluate=%d: %s", evaluation.Code, evaluation.Body.String())
			}
			var preview dto.EvaluateResponse
			if err := json.Unmarshal(evaluation.Body.Bytes(), &preview); err != nil {
				t.Fatal(err)
			}
			if !preview.OK {
				t.Fatalf("preview not OK: %s", evaluation.Body.String())
			}
			argv := append(append([]string(nil), preview.Entrypoint...), preview.Argv...)
			tc.assertArgv(t, argv)

			created := httptest.NewRecorder()
			handler.createDeployment(created, tenantHTTPRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(body)))
			if created.Code != http.StatusCreated {
				t.Fatalf("create=%d: %s", created.Code, created.Body.String())
			}
			var deployment dto.Deployment
			if err := json.Unmarshal(created.Body.Bytes(), &deployment); err != nil {
				t.Fatal(err)
			}
			var want map[string]any
			if err := json.Unmarshal([]byte(tc.quickParams), &want); err != nil {
				t.Fatal(err)
			}
			storedSpeculative := map[string]any{}
			for key, value := range deployment.QuickParams {
				if strings.HasPrefix(key, "speculative_") {
					storedSpeculative[key] = value
				}
			}
			if !reflect.DeepEqual(storedSpeculative, want) {
				t.Fatalf("stored speculative quick_params=%#v, want request %#v; full config=%#v", storedSpeculative, want, deployment.QuickParams)
			}
		})
	}
}

func TestEvaluateTemplateArgsReachEstimator(t *testing.T) {
	st, err := store.Open("file:launch_config_template?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	fixture := store.InferenceModel{
		ModelID: "acme/long", DisplayTitle: "Long", Source: "upstream", Architecture: "llama", ContextLength: 1048576,
		KVBytesPerToken: `{"vllm":62464}`,
		Specs: []store.InferenceSpecRow{{
			Name: "fp8-hopper", Scenario: "balanced", Engine: "vllm", Image: "vllm/vllm-openai:latest", Quantization: "fp8", WeightBytes: 16 << 30,
			WeightSources: `[{"provider":"huggingface","repo_id":"Acme/Long-FP8"}]`,
			GPUs:          `{"vendor":"nvidia","cc":">=9.0"}`,
			Args:          `["--kv-cache-dtype","fp8","--max-model-len","200000","--gpu-memory-utilization","0.95","--max-num-seqs","16","--no-enable-flashinfer-autotune"]`,
		}},
	}
	if err := st.ReconcileInferenceCatalog([]store.InferenceModel{fixture}); err != nil {
		t.Fatal(err)
	}
	template, err := st.InferenceModelByModelID(fixture.ModelID)
	if err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&store.Model{
		Source: "huggingface", SourceID: "Acme/Long-FP8", Revision: "main", Name: "Acme/Long-FP8", WeightBytes: 16 << 30, QuantLabel: "fp8",
		Meta: `{"model_type":"llama","max_position_embeddings":1048576,"num_hidden_layers":2,"hidden_size":64,"num_attention_heads":4,"num_key_value_heads":4,"torch_dtype":"bfloat16"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	launchConfigNode(t, st, "lc-template-node")
	handler := &apiHandlers{d: Deps{Store: st}}
	body := fmt.Sprintf(`{"name":"lc-template","template_id":%d,"model_id":%d,"node_uuid":"lc-template-node","quick_params":{}}`, template.ID, model.ID)

	evaluation := httptest.NewRecorder()
	handler.evaluate(evaluation, tenantHTTPRequest(http.MethodPost, "/api/v1/evaluate", strings.NewReader(body)))
	if evaluation.Code != http.StatusOK {
		t.Fatalf("evaluate=%d: %s", evaluation.Code, evaluation.Body.String())
	}
	var preview dto.EvaluateResponse
	if err := json.Unmarshal(evaluation.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if got := breakdownNumber(t, preview.Breakdown, "max_model_len"); got != 200000 {
		t.Fatalf("breakdown max_model_len=%v, want the template's 200000 rather than config's 1048576", got)
	}
	if got := breakdownNumber(t, preview.Breakdown, "gpu_memory_utilization"); got != 0.95 {
		t.Fatalf("breakdown util=%v, want the template's 0.95", got)
	}
	argv := append(append([]string(nil), preview.Entrypoint...), preview.Argv...)
	joined := strings.Join(argv, " ")
	for _, want := range []string{"--max-model-len 200000", "--kv-cache-dtype fp8", "--gpu-memory-utilization 0.95", "--max-num-seqs 16", "--no-enable-flashinfer-autotune"} {
		if !strings.Contains(joined, want) {
			t.Errorf("argv misses %q: %v", want, argv)
		}
	}
	for _, flag := range []string{"--max-model-len", "--kv-cache-dtype", "--gpu-memory-utilization", "--max-num-seqs"} {
		if countFlag(argv, flag) != 1 {
			t.Errorf("%s must appear exactly once: %v", flag, argv)
		}
	}
	if preview.TemplateParams["kv_cache_dtype"] != "fp8" || fmt.Sprint(preview.TemplateParams["max_num_seqs"]) != "16" {
		t.Fatalf("template_params=%v", preview.TemplateParams)
	}
	if len(preview.TemplateResidualArgs) != 1 || preview.TemplateResidualArgs[0] != "--no-enable-flashinfer-autotune" {
		t.Fatalf("template_residual_args=%v", preview.TemplateResidualArgs)
	}
	if preview.TemplateDeviated {
		t.Fatalf("an untouched template deploy is not a deviation: %s", evaluation.Body.String())
	}

	created := httptest.NewRecorder()
	handler.createDeployment(created, tenantHTTPRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(body)))
	if created.Code != http.StatusCreated {
		t.Fatalf("create=%d: %s", created.Code, created.Body.String())
	}
	var deployment dto.Deployment
	if err := json.Unmarshal(created.Body.Bytes(), &deployment); err != nil {
		t.Fatal(err)
	}
	if deployment.QuickParams["kv_cache_dtype"] != "fp8" || fmt.Sprint(deployment.QuickParams["max_num_seqs"]) != "16" || fmt.Sprint(deployment.QuickParams["gpu_memory_utilization"]) != "0.95" {
		t.Fatalf("stored config must hold the template's dictionary values: %v", deployment.QuickParams)
	}
	if deployment.ExtraArgs != "" || deployment.TemplateDeviated {
		t.Fatalf("template residual belongs to the snapshot, not to user extra_args: extra_args=%q deviated=%v", deployment.ExtraArgs, deployment.TemplateDeviated)
	}
	snapshotRaw, err := json.Marshal(deployment.CatalogSelectionSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot struct {
		ExtraArgs []string `json:"extra_args"`
	}
	if err := json.Unmarshal(snapshotRaw, &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.ExtraArgs) != 1 || snapshot.ExtraArgs[0] != "--no-enable-flashinfer-autotune" {
		t.Fatalf("snapshot extra_args=%v, want only the residual", snapshot.ExtraArgs)
	}
}

func TestEditChatTemplatePreviewKeepsClearedValueOut(t *testing.T) {
	st, err := store.Open("file:edit_chat_template_preview?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	launchConfigNode(t, st, "chat-template-node")
	handler := &apiHandlers{d: Deps{Store: st}}
	const key = "default_chat_template_kwargs"
	const flag = "--default-chat-template-kwargs"
	const initialValue = `{"enable_thinking":true}`
	const replacement = `{"enable_thinking":false}`
	const chat = `[{"type":"openai.chat"}]`
	fixture := store.InferenceModel{
		ModelID: "acme/chat-template", DisplayTitle: "Chat template", Source: "upstream",
		Specs: []store.InferenceSpecRow{{
			Name: "chat", Scenario: "balanced", Engine: "vllm", Image: "vllm/vllm-openai:v0.30.0", Quantization: "bf16", WeightBytes: 4 << 30,
			WeightSources: `[{"provider":"huggingface","repo_id":"acme/chat-template"}]`,
			GPUs:          `{"vendor":"nvidia","cc":">=9.0"}`,
			Args:          `["--default-chat-template-kwargs.enable_thinking=true","--load-format","safetensors"]`,
			APIContract:   `{"operations":` + chat + `}`,
		}},
	}
	if err := st.ReconcileInferenceCatalog([]store.InferenceModel{fixture}); err != nil {
		t.Fatal(err)
	}
	template, err := st.InferenceModelByModelID(fixture.ModelID)
	if err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&store.Model{
		Source: "huggingface", SourceID: fixture.ModelID, Revision: "main",
		Name: fixture.ModelID, WeightBytes: 4 << 30, Operations: chat,
	})
	if err != nil {
		t.Fatal(err)
	}
	request := dto.DeployRequest{
		Name: "chat-template", Engine: "vllm", ModelID: model.ID, TemplateID: template.ID,
		TemplateSpecSource: "upstream", TemplateSpecName: "chat", NodeUUID: "chat-template-node",
	}
	checkPreview := func(req dto.DeployRequest, id uint, want string) {
		t.Helper()
		wire, err := json.Marshal(dto.EvaluateRequest{DeployRequest: req, DeploymentID: id})
		if err != nil {
			t.Fatal(err)
		}
		preview := evaluatePD(t, handler, string(wire))
		argv := append(preview.Entrypoint, preview.Argv...)
		if got, found := flagValue(argv, flag); !preview.OK || got != want || found != (want != "") {
			t.Fatalf("preview chat argument = %q, want %q, argv = %v, errors = %v", got, want, argv, preview.Errors)
		}
		if got, _ := flagValue(argv, "--load-format"); got != "safetensors" {
			t.Fatalf("unrelated template argument = %q, argv = %v", got, argv)
		}
	}
	checkPreview(request, 0, initialValue)
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	handler.createDeployment(rec, httptest.NewRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(string(body))))
	var created dto.Deployment
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || rec.Code != http.StatusCreated || created.QuickParams[key] != initialValue {
		t.Fatalf("create template deployment = %d %s, err=%v", rec.Code, rec.Body.String(), err)
	}
	save := func(draft dto.DeploymentDraft) dto.DeploymentDraft {
		t.Helper()
		status, body := putEdit(t, handler, created.ID, dto.DeploymentEditRequest{BaseRevision: draft.Revision, Deployment: draft.Deployment}, false)
		if status != http.StatusOK {
			t.Fatalf("save edit = %d %s", status, body)
		}
		saved, _ := getDraft(t, handler, created.ID)
		return saved
	}
	draft, _ := getDraft(t, handler, created.ID)
	delete(draft.Deployment.QuickParams, key)
	draft.Deployment.QuickParamsUnset = []string{key}
	cleared := save(draft)
	if _, present := cleared.Deployment.QuickParams[key]; present {
		t.Fatalf("chat value survived clearing: %+v", cleared.Deployment.QuickParams)
	}
	checkPreview(cleared.Deployment, created.ID, "")
	cleared.Deployment.ExtraArgs = flag + " '" + replacement + "'"
	checkPreview(cleared.Deployment, created.ID, replacement)
	updated := save(cleared)
	if updated.Deployment.QuickParams[key] != replacement {
		t.Fatalf("re-added chat value was not saved: %+v", updated.Deployment.QuickParams)
	}
	checkPreview(updated.Deployment, created.ID, replacement)
	checkPreview(request, 0, initialValue)
}

func TestDeployChatTemplateKwargsBackfillsOnlyWithChatCapability(t *testing.T) {
	st, err := store.Open("file:explicit_chat_kwargs?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	launchConfigNode(t, st, "chat-kwargs-node")
	handler := &apiHandlers{d: Deps{Store: st}}
	nonChatModel, err := st.UpsertModel(&store.Model{
		Name: "org/undeclared-chat", Source: "huggingface", SourceID: "org/undeclared-chat",
		Revision: "main", WeightBytes: 4 << 30, Operations: `[]`,
	})
	if err != nil {
		t.Fatal(err)
	}
	chatModel, err := st.UpsertModel(&store.Model{
		Name: "org/chat", Source: "huggingface", SourceID: "org/chat",
		Revision: "main", WeightBytes: 4 << 30, Operations: `[{"type":"openai.chat"}]`,
	})
	if err != nil {
		t.Fatal(err)
	}
	const key = "default_chat_template_kwargs"
	const flag = "--default-chat-template-kwargs"
	const value = `{"enable_thinking":true}`
	for _, tc := range []struct{ name, engine, image, entrypoint string }{
		{"vllm", "vllm", "vllm/vllm-openai:v0.30.0", ""},
		{"sglang-auto", "sglang", "lmsysorg/sglang:v0.5.21", `["sglang","serve"]`},
		{"sglang-diffusion", "sglang", "lmsysorg/sglang:v0.5.21", `["sglang","serve","--model-type","diffusion"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := dto.DeployRequest{
				Name: tc.name, ServedName: tc.name, Engine: tc.engine, Image: tc.image, ModelID: nonChatModel.ID, NodeUUID: "chat-kwargs-node",
				ContainerOverrides: map[string]any{"entrypoint_display": tc.entrypoint},
			}
			encode := func(body any) string {
				raw, err := json.Marshal(body)
				if err != nil {
					t.Fatal(err)
				}
				return string(raw)
			}
			request.ExtraArgs = flag + " '" + value + "'"
			hidden := evaluatePD(t, handler, encode(request))
			if !hidden.OK || hidden.ChatTemplateKwargs != nil || hidden.FormValues[key] != nil ||
				hidden.FormValues["extra_args"] != request.ExtraArgs || hidden.EffectiveParams[key] != value ||
				countFlag(append(hidden.Entrypoint, hidden.Argv...), flag) != 1 {
				t.Fatalf("non-chat deployment lost its custom argument or showed the hidden field: %+v", hidden)
			}
			request.ModelID = chatModel.ID
			preview := evaluatePD(t, handler, encode(request))
			argv := append(preview.Entrypoint, preview.Argv...)
			if got, _ := flagValue(argv, flag); !preview.OK || preview.ChatTemplateKwargs == nil ||
				preview.FormValues[key] != value || preview.FormValues["extra_args"] != "" || countFlag(argv, flag) != 1 || got != value {
				t.Fatalf("argument did not move to the form: %+v, argv=%v", preview, argv)
			}
			// Submit the backfilled form, then verify reopening keeps the same editor.
			request.QuickParams = dto.DeployQuickParams{key: preview.FormValues[key]}
			request.ExtraArgs = ""
			rec := httptest.NewRecorder()
			handler.createDeployment(rec, httptest.NewRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(encode(request))))
			var created dto.Deployment
			if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || rec.Code != http.StatusCreated || created.QuickParams[key] != value {
				t.Fatalf("backfilled value not stored: %d %s, err=%v", rec.Code, rec.Body, err)
			}
			draft, _ := getDraft(t, handler, created.ID)
			previewEdit := func() dto.EvaluateResponse {
				return evaluatePD(t, handler, encode(dto.EvaluateRequest{DeployRequest: draft.Deployment, DeploymentID: created.ID}))
			}
			if reopened := previewEdit(); !reopened.OK || reopened.ChatTemplateKwargs == nil ||
				reopened.FormValues[key] != value || reopened.FormValues["extra_args"] != "" {
				t.Fatalf("reopened draft did not retain the structured field: %+v", reopened)
			}
			draft.Deployment.ExtraArgs = flag + ` '{"enable_thinking":false}' --trust-remote-code`
			if edited := previewEdit(); !edited.OK || edited.FormValues[key] != `{"enable_thinking":false}` ||
				edited.FormValues["extra_args"] != "--trust-remote-code" {
				t.Fatalf("edit backfill did not preserve other custom arguments: %+v", edited)
			}
			draft.Deployment.ExtraArgs = ""
			delete(draft.Deployment.QuickParams, key)
			draft.Deployment.QuickParamsUnset = []string{key}
			if cleared := previewEdit(); !cleared.OK || cleared.EffectiveParams[key] != nil || cleared.ChatTemplateKwargs == nil {
				t.Fatalf("cleared value did not leave the form: %+v", cleared)
			}
			status, body := putEdit(t, handler, created.ID, dto.DeploymentEditRequest{BaseRevision: draft.Revision, Deployment: draft.Deployment}, false)
			if status != http.StatusOK {
				t.Fatalf("clear edit: %d %s", status, body)
			}
		})
	}
}

func TestDeployChatTemplateKwargsWireAndPersistence(t *testing.T) {
	st, err := store.Open("file:deploy_chat_template_kwargs?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	launchConfigNode(t, st, "chat-kwargs-node")
	handler := &apiHandlers{d: Deps{Store: st}}
	const chat = `[{"type":"openai.chat"}]`
	const shortcuts = `{"thinking_keys":["enable_thinking"],"reasoning_effort_options":["low","medium","high"]}`
	for _, tc := range []struct {
		model, engine, image, operations, controls string
	}{
		{"Qwen/Qwen3-0.6B", "sglang", "lmsysorg/sglang:v0.5.21", chat, shortcuts},
		{"deepseek-ai/DeepSeek-V4-Flash", "vllm", "vllm/vllm-openai:v0.30.0", chat, shortcuts},
		{"Qwen/Qwen4-35B-A3B", "vllm", "vllm/vllm-openai:v0.30.0", chat, shortcuts},
		{"org/custom", "vllm", "vllm/vllm-openai:latest", chat, shortcuts},
		{"org/older-vllm", "vllm", "vllm/vllm-openai:v0.22.0", chat, shortcuts},
		{"org/older-sglang", "sglang", "lmsysorg/sglang:v0.5.17", chat, shortcuts},
		{"org/DeepSeek-V4-local", "vllm", "vllm/vllm-openai:v0.30.0", `[]`, ""},
		{"org/embeddings", "vllm", "vllm/vllm-openai:v0.30.0", `[{"type":"openai.embeddings"}]`, ""},
	} {
		t.Run(tc.model+"/"+tc.image, func(t *testing.T) {
			model, err := st.UpsertModel(&store.Model{
				Name: tc.model, Source: "huggingface", SourceID: tc.model, Revision: "main",
				WeightBytes: 4 << 30, Operations: tc.operations,
			})
			if err != nil {
				t.Fatal(err)
			}
			prefix := fmt.Sprintf(`{"name":"chat-kwargs-%d","model_id":%d,"node_uuid":"chat-kwargs-node","engine":%q,"image":%q`,
				model.ID, model.ID, tc.engine, tc.image)
			wire := evaluateWire(t, handler, prefix+"}")
			if got := string(wire["chat_template_kwargs"]); got != tc.controls {
				t.Fatalf("chat_template_kwargs = %s, want %s; response = %v", got, tc.controls, wire["errors"])
			}
			if tc.controls == "" {
				return
			}
			const key = "default_chat_template_kwargs"
			const flag = "--default-chat-template-kwargs"
			const want = `{"custom":{"count":9007199254740993,"float":0.5},"thinking":false}`
			const invalid = `,"quick_params":{"default_chat_template_kwargs":[]}}`
			bad := evaluateWire(t, handler, prefix+invalid)
			var fieldErrors []dto.FieldError
			if err := json.Unmarshal(bad["errors"], &fieldErrors); err != nil || len(fieldErrors) != 1 ||
				fieldErrors[0].Field != key || fieldErrors[0].Code != "QUICK_PARAM_JSON_OBJECT_REQUIRED" {
				t.Fatalf("invalid object response = %s, err = %v", bad["errors"], err)
			}
			checkCreate := func(body string, status int) *httptest.ResponseRecorder {
				t.Helper()
				rec := httptest.NewRecorder()
				handler.createDeployment(rec, httptest.NewRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(body)))
				if rec.Code != status {
					t.Fatalf("create = %d, want %d: %s", rec.Code, status, rec.Body.String())
				}
				return rec
			}
			checkCreate(prefix+invalid, http.StatusBadRequest)
			body := prefix + `,"quick_params":{"default_chat_template_kwargs":{"thinking":false,"custom":{"float":0.5,"count":9007199254740993}}},"extra_args":"--default-chat-template-kwargs '{\"custom\":{\"float\":0.5,\"count\":9007199254740993},\"thinking\":false}'"}`
			preview := evaluatePD(t, handler, body)
			argv := append(append([]string(nil), preview.Entrypoint...), preview.Argv...)
			got, _ := flagValue(argv, flag)
			if !preview.OK || got != want || countFlag(argv, flag) != 1 || preview.FormValues[key] != want {
				t.Fatalf("preview=%+v, argv=%v", preview, argv)
			}
			rec := checkCreate(body, http.StatusCreated)
			var created dto.Deployment
			if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
				t.Fatal(err)
			}
			stored, err := st.GetDeployment(created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if created.QuickParams[key] != want || stored.ExtraArgs != "" {
				t.Fatalf("create=%s, stored extra_args=%q", rec.Body.String(), stored.ExtraArgs)
			}
			var storedParams map[string]any
			if err := json.Unmarshal([]byte(stored.QuickParams), &storedParams); err != nil || storedParams[key] != want {
				t.Fatalf("stored quick_params=%s, err=%v", stored.QuickParams, err)
			}
			draft, _ := getDraft(t, handler, created.ID)
			edit := dto.DeploymentEditRequest{BaseRevision: draft.Revision, Deployment: draft.Deployment}
			if status, response := putEdit(t, handler, created.ID, edit, false); status != http.StatusOK {
				t.Fatalf("saving unchanged draft = %d %s", status, response)
			} else if plan := decodeEditResult(t, response).Plan; plan.Restart || len(plan.Changes) != 0 {
				t.Fatalf("unchanged draft planned changes: %s", response)
			}
			edit.Deployment.QuickParams[key] = nil
			for _, dryRun := range []bool{true, false} {
				status, response := putEdit(t, handler, created.ID, edit, dryRun)
				if status != http.StatusBadRequest || !strings.Contains(response, `"code":"QUICK_PARAM_JSON_OBJECT_REQUIRED"`) {
					t.Fatalf("edit dry_run=%t: %d %s", dryRun, status, response)
				}
			}
			const edited = `{"custom":{"count":9007199254740995,"float":0.5},"thinking":true}`
			edit.Deployment.QuickParams[key] = json.RawMessage(edited)
			status, response := putEdit(t, handler, created.ID, edit, false)
			if status != http.StatusOK {
				t.Fatalf("edit = %d %s", status, response)
			}
			reopened, _ := getDraft(t, handler, created.ID)
			if reopened.Deployment.QuickParams[key] != edited {
				t.Fatalf("saved edit read back as %v", reopened.Deployment.QuickParams)
			}
		})
	}
}

func TestEvaluateChatTemplateDraftFollowsModelCapability(t *testing.T) {
	st, err := store.Open("file:unknown_image_chat_kwargs?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	launchConfigNode(t, st, "unknown-image-node")
	handler := &apiHandlers{d: Deps{Store: st}}
	model, err := st.UpsertModel(&store.Model{
		Name: "org/chat", Source: "huggingface", SourceID: "org/chat",
		Revision: "main", WeightBytes: 4 << 30, Operations: `[{"type":"openai.chat"}]`,
	})
	if err != nil {
		t.Fatal(err)
	}
	nonChatModel, err := st.UpsertModel(&store.Model{
		Name: "org/no-chat", Source: "huggingface", SourceID: "org/no-chat",
		Revision: "main", WeightBytes: 4 << 30, Operations: `[]`,
	})
	if err != nil {
		t.Fatal(err)
	}
	const key = "default_chat_template_kwargs"
	const flag = "--default-chat-template-kwargs"
	body := fmt.Sprintf(`{"name":"chat","model_id":%d,"node_uuid":"unknown-image-node","engine":"vllm","image":"vllm/vllm-openai:latest","quick_params":{%q:"{"}}`, nonChatModel.ID, key)
	invalid := evaluatePD(t, handler, body)
	if value, clear := invalid.FormValues[key]; !invalid.OK || invalid.ChatTemplateKwargs != nil || !clear || value != nil {
		t.Fatalf("unfinished input for a non-chat model should be cleared: %+v", invalid)
	}
	malformed := fmt.Sprintf(`{"name":"chat","model_id":%d,"node_uuid":"unknown-image-node","engine":"vllm","quick_params":{%q:"{"},"extra_args":%q}`,
		nonChatModel.ID, key, "--foo '")
	withError := evaluatePD(t, handler, malformed)
	if value, clear := withError.FormValues[key]; withError.OK || withError.ChatTemplateKwargs != nil ||
		len(withError.Errors) != 1 || withError.Errors[0].Field != "extra_args" ||
		!clear || value != nil || len(withError.FormValues) != 1 {
		t.Fatalf("independent argument error should still clear only the hidden draft: %+v", withError)
	}

	manual := evaluatePD(t, handler, fmt.Sprintf(`{"name":"manual-chat","model_id":%d,"node_uuid":"unknown-image-node","engine":"vllm","image":"vllm/vllm-openai:v0.30.0","container_overrides":{"command_mode":"manual","cmd_display":"exec vllm serve /model --port 8000"}}`, model.ID))
	if _, clear := manual.FormValues[key]; !manual.OK || manual.ChatTemplateKwargs == nil || clear {
		t.Fatalf("manual mode did not keep the disabled controls: %+v", manual)
	}
	badDockerArgs := evaluatePD(t, handler, fmt.Sprintf(`{"model_id":%d,"node_uuid":"unknown-image-node","engine":"vllm","container_overrides":{"docker_args":["--entrypoint=/bin/sh"]}}`, model.ID))
	if badDockerArgs.OK || badDockerArgs.ChatTemplateKwargs == nil || len(badDockerArgs.Errors) == 0 {
		t.Fatalf("an unrelated field error changed chat template controls: %+v", badDockerArgs)
	}
	earlyError := evaluatePD(t, handler, fmt.Sprintf(`{"model_id":%d,"node_uuid":"unknown-image-node","engine":"vllm","quick_params":{%q:"{"},"container_overrides":{"docker_args":["--entrypoint=/bin/sh"]}}`, nonChatModel.ID, key))
	if value, clear := earlyError.FormValues[key]; earlyError.OK || earlyError.ChatTemplateKwargs != nil ||
		len(earlyError.Errors) == 0 || !clear || value != nil || len(earlyError.FormValues) != 1 {
		t.Fatalf("an early container argument error should still clear only the hidden draft: %+v", earlyError)
	}

	for _, tc := range []struct {
		name, engine, image, entrypoint, extra string
	}{
		{name: "vLLM malformed args", engine: "vllm", image: "vllm/vllm-openai:v0.30.0", extra: "--foo '"},
		{name: "SGLang LLM malformed args", engine: "sglang", image: "lmsysorg/sglang:v0.5.21", extra: "--foo '"},
		{name: "SGLang serve malformed args", engine: "sglang", image: "lmsysorg/sglang:v0.5.21", entrypoint: `["sglang","serve"]`, extra: "--model-type llm --foo '"},
		{name: "SGLang serve unknown version", engine: "sglang", image: "lmsysorg/sglang:latest", entrypoint: `["sglang","serve"]`, extra: "--foo '"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"name":"chat","model_id":%d,"node_uuid":"unknown-image-node","engine":%q,"image":%q,"extra_args":%q,"container_overrides":{"entrypoint_display":%q}}`,
				model.ID, tc.engine, tc.image, tc.extra, tc.entrypoint)
			preview := evaluatePD(t, handler, body)
			if preview.ChatTemplateKwargs == nil {
				t.Fatalf("unexpected chat template availability: %+v", preview)
			}
			if preview.OK || len(preview.Errors) != 1 || preview.Errors[0].Field != "extra_args" {
				t.Fatalf("expected an error on custom arguments: %+v", preview)
			}
		})
	}

	create := func(name, image, args string) (uint, dto.DeploymentDraft) {
		t.Helper()
		body := fmt.Sprintf(`{"name":%q,"served_name":%q,"model_id":%d,"node_uuid":"unknown-image-node","engine":"vllm","image":%q,"extra_args":%q}`,
			name, name, model.ID, image, args)
		rec := httptest.NewRecorder()
		handler.createDeployment(rec, httptest.NewRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(body)))
		var created dto.Deployment
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || rec.Code != http.StatusCreated {
			t.Fatalf("create = %d %s, err=%v", rec.Code, rec.Body.String(), err)
		}
		draft, _ := getDraft(t, handler, created.ID)
		return created.ID, draft
	}
	const unknownImage = "vllm/vllm-openai:latest"
	const savedValue = `{"enable_thinking":true}`
	const savedArgs = flag + ` '{"enable_thinking":true}'`
	previewEdit := func(id uint, draft dto.DeploymentDraft) dto.EvaluateResponse {
		t.Helper()
		body, err := json.Marshal(dto.EvaluateRequest{DeployRequest: draft.Deployment, DeploymentID: id})
		if err != nil {
			t.Fatal(err)
		}
		return evaluatePD(t, handler, string(body))
	}
	existingID, existing := create("existing-unknown-chat", unknownImage, savedArgs)
	if preview := previewEdit(existingID, existing); !preview.OK || preview.ChatTemplateKwargs == nil || preview.FormValues[key] != savedValue || preview.FormValues["extra_args"] != "" {
		t.Fatalf("opening existing deployment lost saved args: %+v", preview)
	}
	switchedID, switched := create("switched-unknown-chat", "vllm/vllm-openai:v0.30.0", savedArgs)
	switched.Deployment.Image = unknownImage
	switched.Deployment.QuickParams[key] = "{"
	if preview := previewEdit(switchedID, switched); preview.OK || preview.ChatTemplateKwargs == nil ||
		len(preview.Errors) != 1 || preview.Errors[0].Field != key {
		t.Fatalf("image switch hid the draft or suppressed its error: %+v", preview)
	}
	switched.Deployment.QuickParams[key] = savedValue
	status, response := putEdit(t, handler, switchedID, dto.DeploymentEditRequest{BaseRevision: switched.Revision, Deployment: switched.Deployment}, false)
	if status != http.StatusOK {
		t.Fatalf("save switched draft = %d %s", status, response)
	}
	saved, _ := getDraft(t, handler, switchedID)
	if saved.Deployment.QuickParams[key] != savedValue || saved.Deployment.Image != unknownImage {
		t.Fatalf("saved edit = %+v", saved.Deployment)
	}
}
