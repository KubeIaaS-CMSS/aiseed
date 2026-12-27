package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/proxy/storeplane"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/uxrecord"
)

type boundaryHub struct{ opens atomic.Int64 }

func TestPlaygroundRequiresUserAndTenantBeforeRouting(t *testing.T) {
	st, tenant, _, _, _, _, hub := tenantBoundaryFixture(t)
	var hits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	t.Cleanup(upstream.Close)
	box, err := auth.NewSecretbox("playground-identity-boundary")
	if err != nil {
		t.Fatal(err)
	}
	key, err := store.EncryptAIKey(box, "must-not-leave-without-tenant")
	if err != nil {
		t.Fatal(err)
	}
	config, err := st.CreateAIConfigForTenant(tenant.ID, &store.AIConfig{Name: "private-endpoint", BaseURL: upstream.URL, APIKey: key, Model: "private-model"})
	if err != nil {
		t.Fatal(err)
	}
	p := New(storeplane.New(st), storeNetworks(st), hub, nil, 0)
	t.Cleanup(p.Close)
	for _, identity := range []struct {
		name   string
		claims *auth.Claims
	}{
		{name: "missing_claims"},
		{name: "missing_tenant", claims: &auth.Claims{UserID: 7, Role: "admin"}},
		{name: "missing_user", claims: &auth.Claims{TenantID: tenant.ID, TenantRole: auth.TenantRoleAdmin}},
	} {
		for _, model := range []string{"shared", fmt.Sprintf("external:%d:private-model", config.ID)} {
			t.Run(identity.name+"/"+model, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, "/api/v1/playground/v1/chat/completions", strings.NewReader(fmt.Sprintf(`{"model":%q,"messages":[]}`, model)))
				if identity.claims != nil {
					req = req.WithContext(auth.WithClaims(req.Context(), *identity.claims))
				}
				rec := httptest.NewRecorder()
				p.PlaygroundHandler(box)(rec, req)
				var body struct {
					Error struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("invalid error response: %v: %s", err, rec.Body)
				}
				if rec.Code != http.StatusUnauthorized || body.Error.Code != messages.ErrorUnauthorized {
					t.Fatalf("missing identity routed: status=%d body=%s", rec.Code, rec.Body)
				}
				if hits.Load() != 0 || hub.opens.Load() != 0 {
					t.Fatalf("missing identity reached upstream: external=%d internal=%d", hits.Load(), hub.opens.Load())
				}
			})
		}
	}
}

func (h *boundaryHub) OpenTunnel(context.Context, string, string) (net.Conn, error) {
	h.opens.Add(1)
	return nil, errors.New("unexpected foreign tenant tunnel")
}
func (*boundaryHub) Online(string) bool { return true }

// TestTenantBoundaryKeepsAnUnrestrictedKeyInsideItsTenant verifies that an
// unrestricted key is still tenant-scoped. Tenant B has the only ready
// replica for a shared served name; tenant A must receive a readiness refusal
// rather than being routed to B.
func TestTenantBoundaryKeepsAnUnrestrictedKeyInsideItsTenant(t *testing.T) {
	st, tenantA, tenantB, depA, depB, keyA, hub := tenantBoundaryFixture(t)
	p := New(storeplane.New(st), storeNetworks(st), hub, slog.New(slog.NewTextHandler(io.Discard, nil)), 0)
	t.Cleanup(p.Close)

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"shared","messages":[]}`))
	req.Header.Set("Authorization", "Bearer "+keyA)
	rec := httptest.NewRecorder()
	p.Handler()(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("tenant A request reached tenant B: status=%d body=%s (A=%d B=%d)", rec.Code, rec.Body, tenantA.ID, tenantB.ID)
	}
	if hub.opens.Load() != 0 {
		t.Fatal("tenant A request opened a tunnel for tenant B")
	}
	if depA.TenantID == depB.TenantID || depA.ServedName != depB.ServedName {
		t.Fatal("fixture does not contain two tenant-owned deployments with one served name")
	}
}

func TestTenantBoundaryRejectsOpenAccessAfterSecondTenantExists(t *testing.T) {
	st, _, _, _, _, _, hub := tenantBoundaryFixture(t)
	if err := st.SetSecurityPolicy(store.SecurityPolicy{InferenceOpenAccess: true}); err != nil {
		t.Fatal(err)
	}
	p := New(storeplane.New(st), storeNetworks(st), hub, nil, 0)
	t.Cleanup(p.Close)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"shared","messages":[]}`))
	rec := httptest.NewRecorder()
	p.Handler()(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("multi-tenant open access status=%d body=%s, want 401", rec.Code, rec.Body)
	}
}

func TestInProcessBatchWithoutAPIKeyUsesCallerTenant(t *testing.T) {
	st, tenantA, _, _, _, _, hub := tenantBoundaryFixture(t)
	p := New(storeplane.New(st), storeNetworks(st), hub, nil, 0)
	t.Cleanup(p.Close)
	reply := p.Do(context.Background(), uxrecord.Caller{TenantID: tenantA.ID, Source: uxrecord.SourceBatch}, "/v1/chat/completions", []byte(`{"model":"shared","messages":[]}`))
	if reply.Status != http.StatusServiceUnavailable {
		t.Fatalf("tenant A batch reached tenant B: status=%d body=%s", reply.Status, reply.Body)
	}
	if hub.opens.Load() != 0 {
		t.Fatal("tenant A batch opened a tunnel for tenant B")
	}
}

func TestPlaygroundAndInternalTransportRejectForeignTenantTargets(t *testing.T) {
	st, tenantA, tenantB, depA, depB, _, hub := tenantBoundaryFixture(t)
	p := New(storeplane.New(st), storeNetworks(st), hub, nil, 0)
	t.Cleanup(p.Close)

	claims := auth.Claims{UserID: 7, TenantID: tenantA.ID, TenantRole: auth.TenantRoleAdmin}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/playground/v1/chat/completions", strings.NewReader(`{"model":"shared","messages":[]}`))
	req.Header.Set(instanceHeader, "tenant-b-instance")
	req = req.WithContext(auth.WithClaims(req.Context(), claims))
	rec := httptest.NewRecorder()
	p.PlaygroundHandler(nil)(rec, playgroundTestRequest(t, st, req))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("tenant A pinned tenant B instance status=%d body=%s (A=%d B=%d)", rec.Code, rec.Body, tenantA.ID, tenantB.ID)
	}

	tr := p.InternalTransport(uxrecord.Caller{TenantID: tenantA.ID, Source: uxrecord.SourcePlayground}, depB.ID)
	internal := httptest.NewRequest(http.MethodPost, "http://aiseed.internal/v1/chat/completions", strings.NewReader(`{"model":"shared","messages":[]}`))
	resp, err := tr.RoundTrip(internal)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("tenant A internal target B status=%d body=%s", resp.StatusCode, body)
	}
	if depA.TenantID == depB.TenantID {
		t.Fatal("fixture tenants collapsed")
	}
}

func tenantBoundaryFixture(t *testing.T) (*store.Store, *store.Tenant, *store.Tenant, *store.Deployment, *store.Deployment, string, *boundaryHub) {
	t.Helper()
	st, err := store.Open("file:proxy_tenant_boundary_"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	tenantA, err := st.DefaultTenant()
	if err != nil {
		t.Fatal(err)
	}
	tenantB, err := st.CreateTenant("tenant-b-"+strings.ToLower(strings.ReplaceAll(t.Name(), "/", "-")), "Tenant B", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	modelA, err := st.UpsertModel(&store.Model{TenantID: tenantA.ID, Source: "local", SourceID: "tenant-a-model", Revision: "main", Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	modelB, err := st.UpsertModel(&store.Model{TenantID: tenantB.ID, Source: "local", SourceID: "tenant-b-model", Revision: "main", Name: "b"})
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("tenant-boundary-node", store.HashToken("tenant-boundary-node"), "tenant-boundary-node")
	if err != nil {
		t.Fatal(err)
	}
	depA, err := st.CreateDeployment(&store.Deployment{TenantID: tenantA.ID, Name: "a", ServedName: "shared", ModelID: modelA.ID, NodeID: node.ID, Engine: "vllm", State: store.DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	depB, err := st.CreateDeployment(&store.Deployment{TenantID: tenantB.ID, Name: "b", ServedName: "shared", ModelID: modelB.ID, NodeID: node.ID, Engine: "vllm", State: store.DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInstance(&store.Instance{UUID: "tenant-b-instance", DeploymentID: depB.ID, NodeID: node.ID, State: proto.InstRunning, APIPort: 30101}); err != nil {
		t.Fatal(err)
	}
	keyA, err := st.CreateAPIKeyForTenant("tenant-a-key", 0, tenantA.ID)
	if err != nil {
		t.Fatal(err)
	}
	return st, tenantA, tenantB, depA, depB, keyA, &boundaryHub{}
}
