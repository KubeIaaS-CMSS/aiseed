package api

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestDeploymentOperationsResolveCurrentModelConfig(t *testing.T) {
	st, err := store.Open(t.TempDir()+"/test.db", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node, err := st.RegisterNode("operations-node", store.HashToken("token"), "operations-node")
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := auth.NewTokenSigner("operations-secret", time.Hour)
	token, _ := managementSessionTestToken(t, st, signer, auth.Claims{UserID: 1, Username: "admin", Role: "admin"})
	router := Router(Deps{Store: st, AuthSigner: signer})
	cases := []struct {
		name, operations string
		want             []dto.DeploymentOperation
		curlContains     []string
	}{
		{
			name:         "chat",
			operations:   `[{"type":"openai.chat"}]`,
			want:         []dto.DeploymentOperation{{Type: "openai.chat", Endpoint: "/v1/chat/completions", Renderer: "chat"}},
			curlContains: []string{"$AISEED_URL/v1/chat/completions", `"model":"chat"`},
		},
		{
			name:         "speech",
			operations:   `[{"type":"openai.audio.speech"}]`,
			want:         []dto.DeploymentOperation{{Type: "openai.audio.speech", Endpoint: "/v1/audio/speech", Renderer: "audio"}},
			curlContains: []string{"$AISEED_URL/v1/audio/speech", `"model":"speech"`},
		},
		// Legacy capability and deployment snapshots must not override current
		// model operations.
		{
			name:         "current-over-legacy",
			operations:   `[{"type":"openai.rerank"}]`,
			want:         []dto.DeploymentOperation{{Type: "openai.rerank", Endpoint: "/v1/rerank", Renderer: "rerank"}},
			curlContains: []string{"$AISEED_URL/v1/rerank", `"model":"current-over-legacy"`, `"documents":`},
		},
		{
			name:       "empty",
			operations: `[]`,
			want:       []dto.DeploymentOperation{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "test/" + tc.name, Name: tc.name, Operations: tc.operations})
			if err != nil {
				t.Fatal(err)
			}
			dep, err := st.CreateDeployment(&store.Deployment{TenantID: 1, Name: tc.name, ServedName: tc.name, ModelID: model.ID, NodeID: node.ID, State: "active", Engine: "vllm", CatalogSelectionSnapshot: `{"api":{"operations":[{"type":"openai.audio.speech"}]}}`})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.CreateInstance(&store.Instance{UUID: tc.name, DeploymentID: dep.ID, NodeID: node.ID, State: proto.InstRunning, DesiredStateJSON: `{"launch":{"api_contract":{"operations":[{"type":"openai.embeddings"}]}}}`}); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/deployments", nil)
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
			}
			var rows []struct {
				ID         uint                      `json:"id"`
				Operations []dto.DeploymentOperation `json:"operations"`
			}
			if err := unmarshalList(rec.Body.Bytes(), &rows); err != nil {
				t.Fatal(err)
			}
			for _, row := range rows {
				if row.ID == dep.ID {
					if len(row.Operations) != len(tc.want) {
						t.Fatalf("operations=%+v want=%+v", row.Operations, tc.want)
					}
					for i := range row.Operations {
						if row.Operations[i].Type != tc.want[i].Type || row.Operations[i].Endpoint != tc.want[i].Endpoint || row.Operations[i].Renderer != tc.want[i].Renderer {
							t.Fatalf("operation[%d]=%+v want=%+v", i, row.Operations[i], tc.want[i])
						}
						if row.Operations[i].Curl == "" {
							t.Fatalf("operation[%d].Curl is empty", i)
						}
						for _, substr := range tc.curlContains {
							if !strings.Contains(row.Operations[i].Curl, substr) {
								t.Fatalf("operation[%d].Curl=%q missing %q", i, row.Operations[i].Curl, substr)
							}
						}
					}
					if len(tc.want) == 0 && !reflect.DeepEqual(row.Operations, tc.want) {
						t.Fatalf("operations=%+v want=%+v", row.Operations, tc.want)
					}
					return
				}
			}
			t.Fatal("deployment missing from list")
		})
	}
}
