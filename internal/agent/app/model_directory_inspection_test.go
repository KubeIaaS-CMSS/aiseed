package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
)

func TestRegisterPathInspectionReturnsFactsWithoutChoosingAdmission(t *testing.T) {
	for _, tc := range []struct {
		name       string
		files      map[string]string
		payload    bool
		unfinished string
	}{
		{name: "empty"},
		{name: "only completion marker", files: map[string]string{".aiseed-model-complete.json": "{}"}},
		{name: "unknown layout", files: map[string]string{"custom.weights": "weights"}, payload: true},
		{name: "unfinished download", files: map[string]string{"custom.weights": "weights", "other.part": "partial"}, payload: true, unfinished: "other.part"},
		{name: "multiple entries", files: map[string]string{"a/config.json": `{"architectures":["Qwen3ForCausalLM"]}`, "a/model.safetensors": "weights", "b/config.json": `{"architectures":["Qwen3ForCausalLM"]}`, "b/model.safetensors": "weights"}, payload: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, contents := range tc.files {
				path := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			n := &NodeRuntime{}
			result, err := n.OnRPC(context.Background(), proto.RPCRegisterPath, mustRaw(t, map[string]any{"path": dir, "inspect_metadata": true, "inspect_directory": true}))
			if err != nil {
				t.Fatalf("inspection made an admission decision: %v", err)
			}
			body, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			var wire struct {
				Path      string          `json:"path"`
				Metadata  json.RawMessage `json:"metadata"`
				Directory *struct {
					HasPayload bool   `json:"has_payload"`
					Unfinished string `json:"unfinished_download,omitempty"`
				} `json:"directory"`
			}
			if err := json.Unmarshal(body, &wire); err != nil {
				t.Fatal(err)
			}
			if wire.Path != dir || wire.Directory == nil || wire.Directory.HasPayload != tc.payload || wire.Directory.Unfinished != tc.unfinished || len(wire.Metadata) == 0 {
				t.Fatalf("inspection lost directory or recognition evidence: %s", body)
			}
		})
	}
}
