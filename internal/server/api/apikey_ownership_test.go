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

// API keys are tenant credentials. Their management routes require the
// current tenant administrator; a platform User.Role or key owner does not
// grant an implicit bypass through the ordinary tenant API.
func TestInferenceKeyManagementRequiresTenantAdmin(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })

	admin, err := rig.st.AuthenticateUser("admin", "aiseed-test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	operator := store.User{Username: "key-operator", PasswordHash: admin.PasswordHash, Role: "user"}
	if err := rig.st.DB().Create(&operator).Error; err != nil {
		t.Fatal(err)
	}
	tenant, err := rig.st.DefaultTenant()
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.st.DB().Create(&store.TenantMembership{
		TenantID: tenant.ID, UserID: operator.ID, Role: store.TenantRoleOperator,
		Status: store.MembershipStatusActive, Version: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	rec := rig.do("", http.MethodPost, "/api/v1/auth/login", fmt.Sprintf(`{"username":%q,"password":"aiseed-test-password-2026"}`, operator.Username))
	var login struct {
		Token string `json:"token"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &login) != nil || login.Token == "" {
		t.Fatalf("login=%d %s", rec.Code, rec.Body)
	}

	if rec := rig.do(login.Token, http.MethodPost, "/api/v1/apikeys", `{"name":"operator-key"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("tenant operator created an API key: %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(login.Token, http.MethodGet, "/api/v1/apikeys", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("tenant operator listed API keys: %d %s", rec.Code, rec.Body)
	}

	created := rig.do(rig.session, http.MethodPost, "/api/v1/apikeys", `{"name":"tenant-key"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("tenant admin create=%d %s", created.Code, created.Body)
	}
	var body struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &body); err != nil || body.Key == "" {
		t.Fatalf("created key response=%s", created.Body)
	}
	prefix := auth.PrefixOf(body.Key)
	listed := rig.do(rig.session, http.MethodGet, "/api/v1/apikeys", "")
	if listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), `"name":"tenant-key"`) {
		t.Fatalf("tenant admin list=%d %s", listed.Code, listed.Body)
	}
	if rec := rig.do(rig.session, http.MethodDelete, "/api/v1/apikeys/"+prefix, ""); rec.Code != http.StatusOK {
		t.Fatalf("tenant admin revoke=%d %s", rec.Code, rec.Body)
	}
}
