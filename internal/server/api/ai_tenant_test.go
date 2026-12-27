package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"aiseed.ai/aiseed/internal/server/store"
)

func TestAIReadsUseAuthenticatedActiveTenantAfterSwitch(t *testing.T) {
	ai := &fakeAI{available: true}
	rig := newTokenRig(t, func(d *Deps) { d.AI = ai })
	t.Cleanup(func() { _ = rig.st.Close() })
	var user store.User
	if err := rig.st.DB().Where("username = ?", "admin").First(&user).Error; err != nil {
		t.Fatal(err)
	}
	other := store.Tenant{Slug: "ai-switched", Name: "Switched", Status: store.TenantStatusActive}
	if err := rig.st.DB().Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	if err := rig.st.DB().Create(&store.TenantMembership{TenantID: other.ID, UserID: user.ID, Role: store.TenantRoleAdmin, Status: store.MembershipStatusActive, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	switched := rig.do(rig.session, http.MethodPost, "/api/v1/auth/tenant/switch", fmt.Sprintf(`{"tenant_id":%d}`, other.ID))
	var identity struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(switched.Body.Bytes(), &identity); err != nil || switched.Code != http.StatusOK || identity.Token == "" {
		t.Fatalf("switch=%d %s err=%v", switched.Code, switched.Body, err)
	}
	for _, path := range []string{"/api/v1/ai/instances/subject/findings?tenant_id=1", "/api/v1/ai/models/7/fit?tenant_id=1"} {
		rec := rig.do(identity.Token, http.MethodGet, path, "")
		if rec.Code != http.StatusOK || ai.tenantID != other.ID {
			t.Fatalf("%s=%d tenant=%d want=%d body=%s", path, rec.Code, ai.tenantID, other.ID, rec.Body)
		}
	}
	rec := rig.do(identity.Token, http.MethodPost, "/api/v1/ai/ask?tenant_id=1", `{"task":"ask","question":"hello"}`)
	if rec.Code != http.StatusOK || ai.req.TenantID != other.ID {
		t.Fatalf("ask=%d tenant=%d want=%d body=%s", rec.Code, ai.req.TenantID, other.ID, rec.Body)
	}
	reader, ok := ai.req.API.(interface{ TenantID() uint })
	if !ok || reader.TenantID() != other.ID {
		t.Fatalf("tool reader not bound to active tenant: %T", ai.req.API)
	}
}

func TestAIConfigAPIDoesNotExposeForeignOrUnassignedIntegrations(t *testing.T) {
	rig := newAIConfigRig(t)
	rig.router = Router(Deps{Store: rig.store, AuthSigner: rig.signer, AISecretbox: rig.box, AI: &fakeAI{available: true}, Outside: OutsideSources{AllowPrivateHosts: []string{"127.0.0.1"}}})
	ownID := rig.create(t, `{"name":"own","base_url":"https://api.deepseek.com/v1","model":"own-model"}`)
	second := store.Tenant{Slug: "ai-config-api-other", Name: "Other", Status: store.TenantStatusActive}
	if err := rig.store.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()
	foreign, err := rig.store.CreateAIConfigForTenant(second.ID, &store.AIConfig{Name: "foreign-private-name", BaseURL: upstream.URL, APIKey: "foreign-secret", Model: "foreign-model", ImageInput: true})
	if err != nil {
		t.Fatal(err)
	}
	unassigned := store.AIConfig{Name: "unassigned-private-name", BaseURL: upstream.URL, APIKey: "unassigned-secret", Model: "unassigned-model"}
	if err := rig.store.DB().Create(&unassigned).Error; err != nil {
		t.Fatal(err)
	}
	list := rig.do(t, http.MethodGet, "/api/v1/ai/configs", "")
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"name":"own"`) || strings.Contains(list.Body.String(), "private-name") || strings.Contains(list.Body.String(), "secret") {
		t.Fatalf("list=%d %s", list.Code, list.Body)
	}
	for _, id := range []uint{foreign.ID, unassigned.ID, 999999} {
		for _, tc := range []struct{ method, path, body string }{
			{http.MethodGet, fmt.Sprintf("/api/v1/ai/available?config_id=%d", id), ""},
			{http.MethodPatch, fmt.Sprintf("/api/v1/ai/configs/%d", id), `{"name":"stolen","is_default":true}`},
			{http.MethodDelete, fmt.Sprintf("/api/v1/ai/configs/%d", id), ""},
			{http.MethodPost, "/api/v1/ai/configs/test", fmt.Sprintf(`{"id":%d,"base_url":%q,"model":"m"}`, id, upstream.URL)},
			{http.MethodPost, "/api/v1/ai/configs/test", fmt.Sprintf(`{"id":%d,"base_url":%q,"model":"m","api_key":"supplied-key","proxy_mode":"direct"}`, id, upstream.URL)},
			{http.MethodPost, "/api/v1/ai/configs/models", fmt.Sprintf(`{"id":%d,"base_url":%q,"proxy_mode":"direct"}`, id, upstream.URL)},
		} {
			rec := rig.do(t, tc.method, tc.path, tc.body)
			if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "private-name") {
				t.Errorf("%s %s=%d %s", tc.method, tc.path, rec.Code, rec.Body)
			}
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("unauthorized probes reached upstream %d times", calls.Load())
	}
	own, err := rig.store.AIConfigByID(ownID)
	if err != nil || !own.IsDefault || own.Name != "own" {
		t.Fatalf("own config mutated: %+v %v", own, err)
	}
	got, err := rig.store.AIConfigByID(foreign.ID)
	if err != nil || !got.IsDefault || got.Name != foreign.Name || got.APIKey != "foreign-secret" {
		t.Fatalf("foreign config mutated: %+v %v", got, err)
	}
}

func TestAIAvailabilityOnlyReflectsActiveTenantConfiguration(t *testing.T) {
	rig := newAIConfigRig(t)
	rig.router = Router(Deps{Store: rig.store, AuthSigner: rig.signer, AI: &fakeAI{available: true}})
	second := store.Tenant{Slug: "ai-availability-other", Name: "Other", Status: store.TenantStatusActive}
	if err := rig.store.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := rig.store.CreateAIConfigForTenant(second.ID, &store.AIConfig{Name: "foreign", Model: "foreign-model", ImageInput: true}); err != nil {
		t.Fatal(err)
	}
	rec := rig.do(t, http.MethodGet, "/api/v1/ai/available", "")
	want := `{"permission_modes":["read_only","confirm","auto_reversible","auto_all"],"default_permission_mode":"confirm","available":false,"image_input":false}`
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("availability=%d %s", rec.Code, rec.Body)
	}
	dep, err := rig.store.CreateDeployment(&store.Deployment{TenantID: second.ID, Name: "foreign-deployment", ServedName: "foreign-served", State: store.DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	rec = rig.do(t, http.MethodGet, "/api/v1/ai/available?model=foreign-served", "")
	unknown := rig.do(t, http.MethodGet, "/api/v1/ai/available?model=absent", "")
	if rec.Code != http.StatusBadRequest || unknown.Code != rec.Code || unknown.Body.String() != rec.Body.String() || !strings.Contains(rec.Body.String(), `"code":"FIELD_INVALID"`) || strings.Contains(rec.Body.String(), "foreign-served") {
		t.Fatalf("foreign served name=%d %s", rec.Code, rec.Body)
	}
	rec = rig.do(t, http.MethodPost, "/api/v1/ai/configs", fmt.Sprintf(`{"name":"illegal-reference","source":"inference_service","deployment_id":%d}`, dep.ID))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("foreign deployment config=%d %s", rec.Code, rec.Body)
	}
}
