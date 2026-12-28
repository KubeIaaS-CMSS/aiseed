package deploy

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func jsonMap(t *testing.T, text string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("invalid JSON in test %q: %v", text, err)
	}
	return out
}

func chatTemplateValue(t *testing.T, argv []string) string {
	t.Helper()
	for index, token := range argv {
		if token != "--default-chat-template-kwargs" || index+1 >= len(argv) {
			continue
		}
		return argv[index+1]
	}
	t.Fatalf("--default-chat-template-kwargs not found in %v", argv)
	return ""
}

func hasChatTemplateFlag(argv []string) bool {
	for _, arg := range argv {
		if strings.HasPrefix(arg, "--default-chat-template-kwargs") {
			return true
		}
	}
	return false
}

func buildVLLMWithJSON(value string) []string {
	return BuildVLLM(Params{
		ModelPath: "/model", APIPort: 8000, TensorParallel: 1,
		Quick: LaunchConfig{DefaultChatTemplateKwargs: value},
	}).Argv
}

// The whole chat-template kwargs object is one form value. The adapter emits
// it verbatim (compacted), whether it holds the thinking switch, the effort,
// a number, or a model-specific key - nothing is split or rebuilt.
func TestChatTemplateKwargsReachArgv(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  string
	}{
		{"thinking on", `{"enable_thinking":true}`, `{"enable_thinking":true}`},
		{"thinking off", `{"enable_thinking":false}`, `{"enable_thinking":false}`},
		{"effort word", `{"reasoning_effort":"low"}`, `{"reasoning_effort":"low"}`},
		{"effort number", `{"reasoning_effort":100}`, `{"reasoning_effort":100}`},
		{
			"all keys together",
			`{"enable_thinking":true,"reasoning_effort":"high","thinking":true,"top_k":20}`,
			`{"enable_thinking":true,"reasoning_effort":"high","thinking":true,"top_k":20}`,
		},
		{
			"pretty printed input compacts",
			"{\n  \"enable_thinking\": true\n}",
			`{"enable_thinking":true}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := chatTemplateValue(t, buildVLLMWithJSON(tc.value))
			if !reflect.DeepEqual(jsonMap(t, got), jsonMap(t, tc.want)) {
				t.Fatalf("chat template kwargs = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestChatTemplateKwargsOptional(t *testing.T) {
	built := BuildVLLM(Params{ModelPath: "/model", APIPort: 8000, TensorParallel: 1})
	if hasChatTemplateFlag(built.Argv) {
		t.Fatalf("unset chat-template kwargs still emitted a flag: %v", built.Argv)
	}
}

func TestChatTemplateKwargsJSONValidation(t *testing.T) {
	for _, value := range []string{"example", "{a:1}", `{"enable_thinking":}`} {
		err := ValidateLaunchConfigForEngine(EngineVLLM, LaunchConfig{DefaultChatTemplateKwargs: value})
		if err == nil {
			t.Errorf("invalid JSON %q was accepted", value)
			continue
		}
		if product, ok := err.(interface{ Code() string }); !ok || product.Code() != ErrorQuickParamJSONObject {
			t.Errorf("invalid JSON %q produced %v, want %s", value, err, ErrorQuickParamJSONObject)
		}
	}
	for _, value := range []string{`{"enable_thinking":false}`, `{"reasoning_effort":"high"}`, `{"thinking":true}`} {
		if err := ValidateLaunchConfigForEngine(EngineVLLM, LaunchConfig{DefaultChatTemplateKwargs: value}); err != nil {
			t.Errorf("valid JSON %q was refused: %v", value, err)
		}
	}
}

// The quick form renders only keys in the profile's QuickFormKeys whitelist,
// and the whole value must be a single visible quick field now.
func TestChatTemplateKwargsOnQuickFormWhitelist(t *testing.T) {
	for _, engine := range []string{EngineVLLM, EngineSGLang} {
		profile, err := ProfileForEngine(engine)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, key := range profile.QuickFormKeys {
			seen[key] = true
		}
		if !seen["default_chat_template_kwargs"] {
			t.Errorf("default_chat_template_kwargs is missing from %s QuickFormKeys: %v", engine, profile.QuickFormKeys)
		}
		for _, key := range []string{"enable_thinking", "reasoning_effort"} {
			if seen[key] {
				t.Errorf("%s must not be a separate quick field on %s: %v", key, engine, profile.QuickFormKeys)
			}
		}
	}
}

func TestChatTemplateKwargsDictionaryEntry(t *testing.T) {
	params := engineParams(EngineVLLM)
	spec, ok := params["default_chat_template_kwargs"]
	if !ok {
		t.Fatal("vLLM has no default_chat_template_kwargs dictionary row")
	}
	if spec.Type != "json" || spec.Control != "json" || !spec.Composed {
		t.Fatalf("default_chat_template_kwargs = %s/%s composed=%v", spec.Type, spec.Control, spec.Composed)
	}
	if spec.Flag != "--default-chat-template-kwargs" {
		t.Fatalf("default_chat_template_kwargs flag = %s", spec.Flag)
	}
	if spec.Layout != "quick" {
		t.Fatalf("default_chat_template_kwargs layout = %q, want quick", spec.Layout)
	}
	for _, key := range []string{"enable_thinking", "reasoning_effort"} {
		if _, ok := params[key]; ok {
			t.Fatalf("%s must not be a separate dictionary row", key)
		}
	}
	for _, engine := range []string{EngineVLLM, EngineSGLang} {
		params := engineParams(engine)
		spec, ok := params["default_chat_template_kwargs"]
		if !ok {
			t.Fatalf("%s has no default_chat_template_kwargs dictionary row", engine)
		}
		if spec.Flag != "--default-chat-template-kwargs" || !spec.Composed {
			t.Fatalf("%s default_chat_template_kwargs flag=%q composed=%v", engine, spec.Flag, spec.Composed)
		}
	}
	if !jsonValuedFlag("--default-chat-template-kwargs") {
		t.Fatal("the thinking flag is not registered as JSON-valued for extra-args validation")
	}
}

// Dotted template kwargs fold into one JSON object and land in the single
// field - visible, editable, and gone from the residual so nothing is emitted
// twice (ADR 0020).
func TestChatTemplateKwargsFromTemplateRoundTrip(t *testing.T) {
	m, err := Materialize(MaterializeInput{
		Engine: EngineVLLM,
		TemplateArgs: []string{
			"--default-chat-template-kwargs.thinking=true",
			"--default-chat-template-kwargs.reasoning_effort=high",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := jsonMap(t, m.Quick.DefaultChatTemplateKwargs)
	want := jsonMap(t, `{"thinking":true,"reasoning_effort":"high"}`)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("default_chat_template_kwargs = %s, want %v", m.Quick.DefaultChatTemplateKwargs, want)
	}
	if got := m.TemplateParams["default_chat_template_kwargs"]; got == nil {
		t.Fatalf("template_params missing default_chat_template_kwargs: %#v", m.TemplateParams)
	}
	for _, token := range m.TemplateResidual {
		if strings.HasPrefix(token, "--default-chat-template-kwargs") {
			t.Fatalf("dotted kwargs leaked into template residual: %#v", m.TemplateResidual)
		}
	}
}

func TestFullThinkingJSONStaysWhole(t *testing.T) {
	value := `{"enable_thinking":false,"reasoning_effort":100,"thinking":true}`
	m, err := Materialize(MaterializeInput{
		Engine:       EngineVLLM,
		TemplateArgs: []string{"--default-chat-template-kwargs", value},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(jsonMap(t, m.Quick.DefaultChatTemplateKwargs), jsonMap(t, value)) {
		t.Fatalf("default_chat_template_kwargs = %s, want %s", m.Quick.DefaultChatTemplateKwargs, value)
	}
}

// A form value wins over the template default, and the template's dotted
// tokens are still removed from the residual so nothing is written twice.
func TestChatTemplateFormWinsOverTemplate(t *testing.T) {
	formValue := `{"reasoning_effort":"low"}`
	m, err := Materialize(MaterializeInput{
		Engine:       EngineVLLM,
		TemplateArgs: []string{"--default-chat-template-kwargs.reasoning_effort=high"},
		Raw:          map[string]any{"default_chat_template_kwargs": formValue},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(jsonMap(t, m.Quick.DefaultChatTemplateKwargs), jsonMap(t, formValue)) {
		t.Fatalf("form value lost to template: %s", m.Quick.DefaultChatTemplateKwargs)
	}
	for _, token := range m.TemplateResidual {
		if strings.HasPrefix(token, "--default-chat-template-kwargs") {
			t.Fatalf("dotted kwargs leaked into template residual: %#v", m.TemplateResidual)
		}
	}
}

func TestChatTemplateVariableSpellingDependsOnArgSource(t *testing.T) {
	const value = `{"label":"${tenant}"}`
	for _, tc := range []struct {
		name   string
		engine string
		args   []string
	}{
		{"vllm object", EngineVLLM, []string{ChatTemplateKwargsFlag, value}},
		{"vllm dotted", EngineVLLM, []string{ChatTemplateKwargsFlag + ".label=${tenant}"}},
		{"sglang object", EngineSGLang, []string{ChatTemplateKwargsFlag + "=" + value}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := EffectiveCommand{Mode: CommandEngine}
			user, err := Materialize(MaterializeInput{Engine: tc.engine, Command: &command, ExtraArgs: tc.args})
			if err != nil || user.Quick.DefaultChatTemplateKwargs != value || len(user.UserResidual) != 0 ||
				len(user.Moved) != 1 || user.Moved[0].Key != ChatTemplateKwargsKey {
				t.Fatalf("user argument did not move as a literal: %+v, err=%v", user, err)
			}
			launch := mustEngine(t, tc.engine).Build(Params{Quick: user.Quick, ExtraArgs: user.UserResidual})
			argv := append(launch.Entrypoint, launch.Argv...)
			if got := chatTemplateValue(t, argv); got != value || countFlag(argv, ChatTemplateKwargsFlag) != 1 {
				t.Fatalf("engine arguments = %v, want one %s", argv, value)
			}
			template, err := Materialize(MaterializeInput{Engine: tc.engine, Command: &command, TemplateArgs: tc.args})
			if err != nil || template.Quick.DefaultChatTemplateKwargs != "" || !slices.Equal(template.TemplateResidual, tc.args) {
				t.Fatalf("template placeholder was not preserved: %+v, err=%v", template, err)
			}
		})
	}
}

func TestEditPreviewChatTemplateArgsUsesStoredFlags(t *testing.T) {
	catalog := []string{"--default-chat-template-kwargs", `{"enable_thinking":true}`, "--load-format", "safetensors", "--default-chat-template-kwargs.reasoning_effort=high"}
	snapshot := []string{"--default-chat-template-kwargs.thinking", "${THINKING}", "--default-chat-template-kwargs.reasoning_effort=low", "--load-format", "pt"}
	want := []string{"--default-chat-template-kwargs.thinking", "${THINKING}", "--default-chat-template-kwargs.reasoning_effort=low", "--load-format", "safetensors"}
	if got := EditPreviewChatTemplateArgs(EngineVLLM, catalog, snapshot); !slices.Equal(got, want) {
		t.Fatalf("edit preview arguments = %v, want %v", got, want)
	}
}

func TestStoredChatTemplateArgsSurviveNormalizationAndExport(t *testing.T) {
	for _, tc := range []struct {
		name     string
		engine   string
		template []string
		user     []string
	}{
		{
			name:     "vLLM dotted keys in both layers",
			engine:   EngineVLLM,
			template: []string{"--default-chat-template-kwargs.thinking=true"},
			user:     []string{"--default-chat-template-kwargs.reasoning_effort=high"},
		},
		{
			name:   "vLLM JSON argument",
			engine: EngineVLLM,
			user:   []string{ChatTemplateKwargsFlag, `{"enable_thinking":true}`},
		},
		{
			name:     "SGLang JSON argument",
			engine:   EngineSGLang,
			template: []string{ChatTemplateKwargsFlag, `{"enable_thinking":false}`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := StoredLaunchConfig{
				Engine:          tc.engine,
				QuickParamsJSON: "{}",
				ExtraArgsText:   FormatArgsText(tc.user),
				TemplateArgs:    tc.template,
			}
			normalized, changed, err := NormalizeStoredLaunchConfig(row)
			if err != nil || changed {
				t.Errorf("NormalizeStoredLaunchConfig(%+v) = %+v, changed=%v, err=%v", row, normalized, changed, err)
			}

			exported, err := ExportLaunchArgs(tc.engine, LaunchConfig{}, tc.template, tc.user)
			if err != nil {
				t.Fatal(err)
			}
			want := append(slices.Clone(tc.template), tc.user...)
			start := len(exported.Args) - len(want)
			if start < 0 || !slices.Equal(exported.Args[start:], want) {
				t.Fatalf("exported argv = %v, want preserved arguments %v at the end", exported.Args, want)
			}
		})
	}
}
