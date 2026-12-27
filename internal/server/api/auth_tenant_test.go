package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestTenantListAndExplicitSwitchIssueScopedSession(t *testing.T) {
	trig := newTokenRig(t)
	t.Cleanup(func() { _ = trig.st.Close() })
	admin, err := trig.st.AuthenticateUser("admin", "aiseed-test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	if err := trig.st.DB().Create(&store.Tenant{Slug: "second", Name: "Second", Status: store.TenantStatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	var second store.Tenant
	if err := trig.st.DB().Where("slug = ?", "second").First(&second).Error; err != nil {
		t.Fatal(err)
	}
	if err := trig.st.DB().Create(&store.TenantMembership{TenantID: second.ID, UserID: admin.ID, Role: store.TenantRoleViewer, Status: store.MembershipStatusActive, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	list := trig.do(trig.session, http.MethodGet, "/api/v1/auth/tenants", "")
	if list.Code != http.StatusOK {
		t.Fatalf("tenant list status=%d body=%s", list.Code, list.Body)
	}
	var listed struct {
		Memberships []struct {
			TenantID uint `json:"tenant_id"`
		} `json:"memberships"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &listed); err != nil || len(listed.Memberships) != 2 {
		t.Fatalf("tenant list=%s err=%v", list.Body, err)
	}
	// Switching replaces this login with one bound to the selected tenant.
	switched := trig.do(trig.session, http.MethodPost, "/api/v1/auth/tenant/switch", fmt.Sprintf(`{"tenant_id":%d}`, second.ID))
	if switched.Code != http.StatusOK {
		t.Fatalf("tenant switch status=%d body=%s", switched.Code, switched.Body)
	}
	var out struct {
		Token    string `json:"token"`
		TenantID uint   `json:"tenant_id"`
	}
	if err := json.Unmarshal(switched.Body.Bytes(), &out); err != nil || out.Token == "" || out.TenantID != second.ID {
		t.Fatalf("switch response=%s err=%v", switched.Body, err)
	}
}

func TestDeploymentServiceRequiresRequestPrincipal(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	dep, err := rig.st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "requires-tenant", State: store.DeployStopped})
	if err != nil {
		t.Fatal(err)
	}
	h := &apiHandlers{d: Deps{Store: rig.st}}
	if _, err := h.deployments().CheckLifecycle(context.Background(), dep.ID, "start"); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Fatalf("missing principal: %v", err)
	}
}

func TestPlatformTenantCatalogRequiresSelectionAndAuditsAccess(t *testing.T) {
	trig := newTokenRig(t)
	t.Cleanup(func() { _ = trig.st.Close() })
	admin, err := trig.st.AuthenticateUser("admin", "aiseed-test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	second := store.Tenant{Slug: "platform-before-selection", Name: "Platform Before Selection", Status: store.TenantStatusActive}
	if err := trig.st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	if err := trig.st.DB().Create(&store.TenantMembership{TenantID: second.ID, UserID: admin.ID, Role: store.TenantRoleAdmin, Status: store.MembershipStatusActive, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	login := trig.do("", http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"aiseed-test-password-2026"}`)
	if login.Code != http.StatusOK {
		t.Fatalf("login=%d %s", login.Code, login.Body)
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(login.Body.Bytes(), &body); err != nil || body.Token == "" {
		t.Fatalf("login response=%s err=%v", login.Body, err)
	}
	cat := trig.do(body.Token, http.MethodGet, "/api/v1/platform/tenants?reason=bootstrap", "")
	if cat.Code != http.StatusConflict || strings.Contains(cat.Body.String(), second.Name) {
		t.Fatalf("platform catalog before selection=%d %s", cat.Code, cat.Body)
	}
	switched := trig.do(body.Token, http.MethodPost, "/api/v1/auth/tenant/switch", fmt.Sprintf(`{"tenant_id":%d}`, second.ID))
	var selected struct {
		Token string `json:"token"`
	}
	if switched.Code != http.StatusOK || json.Unmarshal(switched.Body.Bytes(), &selected) != nil || selected.Token == "" {
		t.Fatalf("selection failed: %d", switched.Code)
	}
	if rec := trig.do(selected.Token, http.MethodGet, "/api/v1/platform/tenants", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing reason: %d", rec.Code)
	}
	capability := platformTestCapability(t, trig.h, selected.Token, auth.PlatformTenantCatalog, 0, "bootstrap")
	cat = platformTestRequest(trig.h, selected.Token, capability, http.MethodGet, "/api/v1/platform/tenants?reason=bootstrap", "", "bootstrap")
	if cat.Code != http.StatusOK || !strings.Contains(cat.Body.String(), second.Name) {
		t.Fatalf("catalog after selection=%d %s", cat.Code, cat.Body)
	}
	var events []store.AuditEvent
	if err := trig.st.DB().Where("action = ?", "platform.tenant.list").Find(&events).Error; err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].ActorTenantID != second.ID || events[0].ActorUserID != admin.ID || events[0].CorrelationID == "" || events[0].Reason != "bootstrap" || events[0].ResultCode != "OK" {
		t.Fatalf("catalog audit: %+v", events)
	}
}

func TestAPIKeysAreInvisibleAcrossActiveTenants(t *testing.T) {
	trig := newTokenRig(t)
	t.Cleanup(func() { _ = trig.st.Close() })
	admin, err := trig.st.AuthenticateUser("admin", "aiseed-test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	// Keep the original login in tenant A; switch an independent login to B.
	switchSession := tenantTestLoginToken(t, trig)
	second := store.Tenant{Slug: "key-isolation", Name: "Key Isolation", Status: store.TenantStatusActive}
	if err := trig.st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	if err := trig.st.DB().Create(&store.TenantMembership{TenantID: second.ID, UserID: admin.ID, Role: store.TenantRoleAdmin, Status: store.MembershipStatusActive, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	create := func(token, name string) string {
		t.Helper()
		rec := trig.do(token, http.MethodPost, "/api/v1/apikeys", fmt.Sprintf(`{"name":%q}`, name))
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", name, rec.Code, rec.Body)
		}
		var out struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Key == "" {
			t.Fatalf("create response=%s err=%v", rec.Body, err)
		}
		return out.Key
	}
	listNames := func(token string) []string {
		t.Helper()
		rec := trig.do(token, http.MethodGet, "/api/v1/apikeys", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("list: %d %s", rec.Code, rec.Body)
		}
		var page struct {
			Items []struct {
				Name string `json:"name"`
			} `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(page.Items))
		for _, item := range page.Items {
			names = append(names, item.Name)
		}
		return names
	}
	keyA := create(trig.session, "default-key")
	switched := trig.do(switchSession, http.MethodPost, "/api/v1/auth/tenant/switch", fmt.Sprintf(`{"tenant_id":%d}`, second.ID))
	if switched.Code != http.StatusOK {
		t.Fatalf("switch: %d %s", switched.Code, switched.Body)
	}
	var switchedBody struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(switched.Body.Bytes(), &switchedBody); err != nil || switchedBody.Token == "" {
		t.Fatalf("switch response=%s err=%v", switched.Body, err)
	}
	keyB := create(switchedBody.Token, "second-key")
	if got := listNames(trig.session); len(got) != 1 || got[0] != "default-key" {
		t.Fatalf("default tenant keys=%v", got)
	}
	if got := listNames(switchedBody.Token); len(got) != 1 || got[0] != "second-key" {
		t.Fatalf("second tenant keys=%v", got)
	}
	identityA, ok := trig.st.ResolveAPIKey(keyA)
	if !ok || identityA.TenantID == 0 || identityA.TenantID == second.ID {
		t.Fatalf("default identity=%+v valid=%v", identityA, ok)
	}
	identityB, ok := trig.st.ResolveAPIKey(keyB)
	if !ok || identityB.TenantID != second.ID {
		t.Fatalf("second identity=%+v valid=%v", identityB, ok)
	}
	if rec := trig.do(trig.session, http.MethodDelete, "/api/v1/apikeys/"+auth.PrefixOf(keyB), ""); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant revoke status=%d body=%s", rec.Code, rec.Body)
	}
}

func TestPlatformTokensAreInvisibleAcrossActiveTenants(t *testing.T) {
	trig := newTokenRig(t)
	t.Cleanup(func() { _ = trig.st.Close() })
	admin, err := trig.st.AuthenticateUser("admin", "aiseed-test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	// Separate logins prove resource isolation without reusing a revoked login.
	switchSession := tenantTestLoginToken(t, trig)
	second := store.Tenant{Slug: "platform-token-isolation", Name: "Platform Token Isolation", Status: store.TenantStatusActive}
	if err := trig.st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	if err := trig.st.DB().Create(&store.TenantMembership{TenantID: second.ID, UserID: admin.ID, Role: store.TenantRoleAdmin, Status: store.MembershipStatusActive, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	mint := func(session string, name string) uint {
		t.Helper()
		rec := trig.do(session, http.MethodPost, "/api/v1/platform-tokens", fmt.Sprintf(`{"name":%q}`, name))
		if rec.Code != http.StatusCreated {
			t.Fatalf("mint %s: %d %s", name, rec.Code, rec.Body)
		}
		var out struct {
			Item struct {
				ID uint `json:"id"`
			} `json:"item"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Item.ID == 0 {
			t.Fatalf("mint response=%s err=%v", rec.Body, err)
		}
		return out.Item.ID
	}
	defaultID := mint(trig.session, "default-platform")
	switched := trig.do(switchSession, http.MethodPost, "/api/v1/auth/tenant/switch", fmt.Sprintf(`{"tenant_id":%d}`, second.ID))
	if switched.Code != http.StatusOK {
		t.Fatalf("switch: %d %s", switched.Code, switched.Body)
	}
	var switchedBody struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(switched.Body.Bytes(), &switchedBody); err != nil || switchedBody.Token == "" {
		t.Fatalf("switch response=%s err=%v", switched.Body, err)
	}
	secondID := mint(switchedBody.Token, "second-platform")
	if rec := trig.do(trig.session, http.MethodDelete, fmt.Sprintf("/api/v1/platform-tokens/%d", secondID), ""); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant platform token revoke status=%d body=%s", rec.Code, rec.Body)
	}
	if rec := trig.do(switchedBody.Token, http.MethodDelete, fmt.Sprintf("/api/v1/platform-tokens/%d", defaultID), ""); rec.Code != http.StatusNotFound {
		t.Fatalf("reverse cross-tenant platform token revoke status=%d body=%s", rec.Code, rec.Body)
	}
}

func TestDeploymentListIsScopedToActiveTenant(t *testing.T) {
	trig := newTokenRig(t)
	t.Cleanup(func() { _ = trig.st.Close() })
	admin, err := trig.st.AuthenticateUser("admin", "aiseed-test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	var defaultTenant store.Tenant
	if err := trig.st.DB().Where("slug = ?", "default").First(&defaultTenant).Error; err != nil {
		t.Fatal(err)
	}
	second := store.Tenant{Slug: "deployment-list-isolation", Name: "Deployment List Isolation", Status: store.TenantStatusActive}
	if err := trig.st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	if err := trig.st.DB().Create(&store.TenantMembership{TenantID: second.ID, UserID: admin.ID, Role: store.TenantRoleAdmin, Status: store.MembershipStatusActive, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := trig.st.CreateDeployment(&store.Deployment{TenantID: defaultTenant.ID, Name: "default-deployment", ServedName: "same-name"}); err != nil {
		t.Fatal(err)
	}
	if _, err := trig.st.CreateDeployment(&store.Deployment{TenantID: second.ID, Name: "second-deployment", ServedName: "same-name"}); err != nil {
		t.Fatal(err)
	}
	listNames := func(token string) []string {
		t.Helper()
		rec := trig.do(token, http.MethodGet, "/api/v1/deployments?page=1&page_size=50", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("deployment list: %d %s", rec.Code, rec.Body)
		}
		var page struct {
			Items []struct {
				Name string `json:"name"`
			} `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(page.Items))
		for _, item := range page.Items {
			names = append(names, item.Name)
		}
		return names
	}
	if got := listNames(trig.session); len(got) != 1 || got[0] != "default-deployment" {
		t.Fatalf("default deployment list=%v", got)
	}
	switched := trig.do(trig.session, http.MethodPost, "/api/v1/auth/tenant/switch", fmt.Sprintf(`{"tenant_id":%d}`, second.ID))
	if switched.Code != http.StatusOK {
		t.Fatalf("switch: %d %s", switched.Code, switched.Body)
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(switched.Body.Bytes(), &body); err != nil || body.Token == "" {
		t.Fatalf("switch response=%s err=%v", switched.Body, err)
	}
	if got := listNames(body.Token); len(got) != 1 || got[0] != "second-deployment" {
		t.Fatalf("second deployment list=%v", got)
	}
}

func TestModelsAreInvisibleAcrossActiveTenants(t *testing.T) {
	trig := newTokenRig(t)
	t.Cleanup(func() { _ = trig.st.Close() })
	admin, err := trig.st.AuthenticateUser("admin", "aiseed-test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	var first store.Tenant
	if err := trig.st.DB().Where("slug = ?", "default").First(&first).Error; err != nil {
		t.Fatal(err)
	}
	second := store.Tenant{Slug: "model-api-isolation", Name: "Model API Isolation", Status: store.TenantStatusActive}
	if err := trig.st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	if err := trig.st.DB().Create(&store.TenantMembership{TenantID: second.ID, UserID: admin.ID, Role: store.TenantRoleAdmin, Status: store.MembershipStatusActive, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	firstModel, err := trig.st.UpsertModel(&store.Model{TenantID: first.ID, Source: "huggingface", SourceID: "Acme/Same", Revision: "main", Name: "first-model"})
	if err != nil {
		t.Fatal(err)
	}
	secondModel, err := trig.st.UpsertModel(&store.Model{TenantID: second.ID, Source: "huggingface", SourceID: "Acme/Same", Revision: "main", Name: "second-model"})
	if err != nil {
		t.Fatal(err)
	}
	list := func(token string) []string {
		t.Helper()
		rec := trig.do(token, http.MethodGet, "/api/v1/models", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("model list: %d %s", rec.Code, rec.Body)
		}
		var page struct {
			Items []struct {
				Name string `json:"name"`
			} `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		out := make([]string, 0, len(page.Items))
		for _, item := range page.Items {
			out = append(out, item.Name)
		}
		return out
	}
	if got := list(trig.session); len(got) != 1 || got[0] != firstModel.Name {
		t.Fatalf("first model list=%v", got)
	}
	switched := trig.do(trig.session, http.MethodPost, "/api/v1/auth/tenant/switch", fmt.Sprintf(`{"tenant_id":%d}`, second.ID))
	if switched.Code != http.StatusOK {
		t.Fatalf("switch: %d %s", switched.Code, switched.Body)
	}
	var switchedBody struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(switched.Body.Bytes(), &switchedBody); err != nil || switchedBody.Token == "" {
		t.Fatalf("switch response=%s err=%v", switched.Body, err)
	}
	if got := list(switchedBody.Token); len(got) != 1 || got[0] != secondModel.Name {
		t.Fatalf("second model list=%v", got)
	}
	if rec := trig.do(switchedBody.Token, http.MethodGet, fmt.Sprintf("/api/v1/models/%d", firstModel.ID), ""); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant model detail status=%d body=%s", rec.Code, rec.Body)
	}
}
