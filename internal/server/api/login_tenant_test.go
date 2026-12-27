package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestTenantLoginWithMultipleMembershipsRequiresSelection(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	admin, err := rig.st.AuthenticateUser("admin", "aiseed-test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	second := store.Tenant{Slug: "login-second", Name: "Second", Status: store.TenantStatusActive}
	if err := rig.st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	if err := rig.st.DB().Create(&store.TenantMembership{TenantID: second.ID, UserID: admin.ID, Role: store.TenantRoleViewer, Status: store.MembershipStatusActive, Version: 3}).Error; err != nil {
		t.Fatal(err)
	}
	login := rig.do("", http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"aiseed-test-password-2026"}`)
	var out struct {
		Token string `json:"token"`
	}
	if login.Code != http.StatusOK || json.Unmarshal(login.Body.Bytes(), &out) != nil || out.Token == "" {
		t.Fatalf("multi-membership login: status=%d", login.Code)
	}
	list := rig.do(out.Token, http.MethodGet, "/api/v1/auth/tenants", "")
	var tenants struct {
		ActiveTenantID uint             `json:"active_tenant_id"`
		Memberships    []map[string]any `json:"memberships"`
	}
	if list.Code != http.StatusOK || json.Unmarshal(list.Body.Bytes(), &tenants) != nil || tenants.ActiveTenantID != 0 || len(tenants.Memberships) != 2 {
		t.Fatalf("tenant selection: status=%d body=%s", list.Code, list.Body)
	}
	blocked := rig.do(out.Token, http.MethodPost, "/api/v1/apikeys", `{"name":"must-not-create"}`)
	if blocked.Code != http.StatusConflict || !strings.Contains(blocked.Body.String(), `"code":"TENANT_SWITCH_REQUIRED"`) {
		t.Fatalf("selection session accessed business resources: status=%d body=%s", blocked.Code, blocked.Body)
	}
	switched := rig.do(out.Token, http.MethodPost, "/api/v1/auth/tenant/switch", fmt.Sprintf(`{"tenant_id":%d}`, second.ID))
	var selected struct {
		TenantID          uint   `json:"tenant_id"`
		MembershipVersion uint64 `json:"membership_version"`
	}
	if switched.Code != http.StatusOK || json.Unmarshal(switched.Body.Bytes(), &selected) != nil || selected.TenantID != second.ID || selected.MembershipVersion != 3 {
		t.Fatalf("explicit selection failed: status=%d", switched.Code)
	}
}

func TestTenantLoginDoesNotAdoptUnassignedAccount(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	hash, err := auth.HashPassword("aiseed-test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	user := store.User{Username: "unassigned-login", PasswordHash: hash, Role: "admin"}
	if err := rig.st.DB().Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	rec := rig.do("", http.MethodPost, "/api/v1/auth/login", `{"username":"unassigned-login","password":"aiseed-test-password-2026"}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"code":"TENANT_MEMBERSHIP_REQUIRED"`) {
		t.Errorf("unassigned login: status=%d body=%s", rec.Code, rec.Body)
	}
	if len(rec.Result().Cookies()) != 0 || strings.Contains(rec.Body.String(), `"token":`) {
		t.Error("rejected login issued credentials")
	}
	for _, model := range []any{&store.TenantMembership{}, &store.ManagementSession{}} {
		var count int64
		if err := rig.st.DB().Model(model).Where("user_id = ?", user.ID).Count(&count).Error; err != nil || count != 0 {
			t.Errorf("unassigned login created %T: count=%d err=%v", model, count, err)
		}
	}
}
