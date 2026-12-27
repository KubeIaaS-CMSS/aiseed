package inferenceapi

import (
	"testing"

	"aiseed.ai/aiseed/internal/server/store"
)

func TestModelContractUsesOnlyCurrentOperations(t *testing.T) {
	tests := []struct {
		name       string
		operations string
		want       []string
	}{
		{name: "valid", operations: `[{"type":" OPENAI.CHAT "}]`, want: []string{OperationChat}},
		{name: "empty array", operations: `[]`},
		{name: "missing"},
		{name: "malformed", operations: `{not-json`},
		{name: "unsupported", operations: `[{"type":"openai.invalid"}]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ModelContract(&store.Model{Operations: tt.operations})
			if len(got.Operations) != len(tt.want) {
				t.Fatalf("operations=%+v want types=%v", got.Operations, tt.want)
			}
			for i, want := range tt.want {
				if got.Operations[i].Type != want {
					t.Fatalf("operations[%d]=%q want %q", i, got.Operations[i].Type, want)
				}
			}
		})
	}
}

func TestModelContractNormalizesConfiguredDefaults(t *testing.T) {
	got := ModelContract(&store.Model{Operations: `[{"type":"openai.rerank"}]`})
	if len(got.Operations) != 1 || got.Operations[0].Endpoint != "/v1/rerank" || got.Operations[0].Mode != "sync" {
		t.Fatalf("normalized contract=%+v", got)
	}
}

type operationsFixture struct {
	raw   string
	err   error
	calls []uint
}

func (f *operationsFixture) ModelOperations(id uint) (string, error) {
	f.calls = append(f.calls, id)
	return f.raw, f.err
}

func TestResolveDeploymentContractReadsOnlyItsModelAndCurrentOperations(t *testing.T) {
	reader := &operationsFixture{raw: `[{"type":"openai.chat"}]`}
	dep := &store.Deployment{TenantID: 1, ModelID: 19}
	if got := ResolveDeploymentContract(reader, dep); len(got.Operations) != 1 || got.Operations[0].Type != OperationChat {
		t.Fatalf("contract=%+v", got)
	}
	reader.raw = `[{"type":"openai.rerank"}]`
	if got := ResolveDeploymentContract(reader, dep); len(got.Operations) != 1 || got.Operations[0].Type != OperationRerank {
		t.Fatalf("updated contract=%+v", got)
	}
	if len(reader.calls) != 2 || reader.calls[0] != 19 || reader.calls[1] != 19 {
		t.Fatalf("reads=%v", reader.calls)
	}
	if got := ResolveDeploymentContract(reader, (*store.Deployment)(nil)); len(got.Operations) != 0 || len(reader.calls) != 2 {
		t.Fatalf("nil deployment contract=%+v reads=%v", got, reader.calls)
	}
	if got := ModelContract((*store.Model)(nil)); len(got.Operations) != 0 {
		t.Fatalf("nil model=%+v", got)
	}
}
