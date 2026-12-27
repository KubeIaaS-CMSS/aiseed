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

func TestInferenceKeySuspensionAPI(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	deployment, err := rig.st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "suspension-target", ServedName: "suspension-target"})
	if err != nil {
		t.Fatal(err)
	}
	full, err := rig.st.CreateScopedAPIKey("gateway", 0,
		store.APIKeyScope{Restricted: true, DeploymentIDs: []uint{deployment.ID}})
	if err != nil {
		t.Fatal(err)
	}
	prefix := auth.PrefixOf(full)
	path := "/api/v1/apikeys/" + prefix + "/suspension"
	identity, ok := rig.st.ResolveAPIKey(full)
	if !ok || !identity.Allows(deployment.ID) {
		t.Fatalf("new key identity: %+v, valid=%t", identity, ok)
	}

	update := func(path, payload string, status int, code string) {
		t.Helper()
		rec := rig.do(rig.session, http.MethodPut, path, payload)
		if rec.Code != status || (code != "" && !strings.Contains(rec.Body.String(), `"code":"`+code+`"`)) ||
			(status == http.StatusNoContent && rec.Body.Len() != 0) {
			t.Fatalf("suspension %s=%d %s, want %d %s", payload, rec.Code, rec.Body, status, code)
		}
	}
	list := func() map[string]any {
		t.Helper()
		rec := rig.do(rig.session, http.MethodGet, "/api/v1/apikeys", "")
		var page struct {
			Items []map[string]any `json:"items"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &page) != nil || len(page.Items) != 1 ||
			strings.Contains(rec.Body.String(), full) {
			t.Fatalf("list status=%d, want one safe item", rec.Code)
		}
		return page.Items[0]
	}

	before := list()
	if before["status"] != "active" {
		t.Fatalf("initial status=%v", before["status"])
	}
	if _, present := before["suspended_at"]; present {
		t.Fatalf("active key exposed suspended_at: %v", before)
	}
	actions, _ := before["actions"].(map[string]any)
	if !actions["suspend"].(bool) || actions["resume"].(bool) {
		t.Fatalf("active actions=%v", actions)
	}
	update("/api/v1/apikeys/gw-unknown00/suspension", `{"suspended":true}`, http.StatusNotFound, ErrorAPIKeyNotFound)
	for _, invalid := range []string{`{}`, `{"suspended":"yes"}`, `{"paused":true}`} {
		update(path, invalid, http.StatusBadRequest, ErrorFieldInvalid)
	}
	read := rig.mint("read")
	if rec := rig.do(read, http.MethodPut, path, `{"suspended":true}`); rec.Code != http.StatusForbidden {
		t.Fatalf("read-only credential suspended a key: %d %s", rec.Code, rec.Body)
	}
	update(path, `{"suspended":true}`, http.StatusNoContent, "")
	if _, ok := rig.st.ResolveAPIKey(full); ok {
		t.Fatal("suspended key still authenticated")
	}
	scope, err := rig.st.APIKeyScopeByID(identity.KeyID)
	if err != nil || !scope.Allows(deployment.ID) || scope.Allows(deployment.ID+1) {
		t.Fatalf("suspension changed accepted work's scope: %+v, %v", scope, err)
	}
	suspended := list()
	if suspended["status"] != "suspended" || suspended["suspended_at"] == nil {
		t.Fatalf("suspended item=%v", suspended)
	}
	actions, _ = suspended["actions"].(map[string]any)
	if actions["suspend"].(bool) || !actions["resume"].(bool) {
		t.Fatalf("suspended actions=%v", actions)
	}
	update(path, `{"suspended":true}`, http.StatusNoContent, "")
	update(path, `{"suspended":false}`, http.StatusNoContent, "")
	resumed, ok := rig.st.ResolveAPIKey(full)
	if !ok || resumed.KeyID != identity.KeyID || !resumed.Allows(deployment.ID) {
		t.Fatalf("original credential did not resume: %+v, valid=%t", resumed, ok)
	}
	if rec := rig.do(rig.session, http.MethodGet, "/api/v1/apikeys", ""); rec.Code != http.StatusOK ||
		strings.Contains(rec.Body.String(), `"suspended_at"`) {
		t.Fatalf("resumed key still exposed suspension time: %d %s", rec.Code, rec.Body)
	}
	if err := rig.st.RevokeAPIKey(prefix); err != nil {
		t.Fatal(err)
	}
	update(path, `{"suspended":false}`, http.StatusConflict, ErrorAPIKeySuspensionState)
}

func TestInferenceKeySuspensionRequiresTenantAdmin(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	admin, err := rig.st.AuthenticateUser("admin", "aiseed-test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	user := store.User{Username: "suspension-owner", PasswordHash: admin.PasswordHash, Role: "user"}
	if err := rig.st.DB().Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	tenant, err := rig.st.DefaultTenant()
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.st.DB().Create(&store.TenantMembership{TenantID: tenant.ID, UserID: user.ID, Role: store.TenantRoleOperator, Status: store.MembershipStatusActive, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	rec := rig.do("", http.MethodPost, "/api/v1/auth/login", fmt.Sprintf(`{"username":%q,"password":"aiseed-test-password-2026"}`, user.Username))
	var login struct {
		Token string `json:"token"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &login) != nil || login.Token == "" {
		t.Fatalf("login=%d %s", rec.Code, rec.Body)
	}
	full, err := rig.st.CreateAPIKey("owned", user.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/apikeys/" + auth.PrefixOf(full) + "/suspension"
	if rec := rig.do(login.Token, http.MethodPut, path, `{"suspended":true}`); rec.Code != http.StatusForbidden {
		t.Fatalf("tenant operator suspension=%d %s", rec.Code, rec.Body)
	}
	if _, ok := rig.st.ResolveAPIKey(full); !ok {
		t.Fatal("forbidden suspension changed the key")
	}
	if rec := rig.do(rig.session, http.MethodPut, path, `{"suspended":false}`); rec.Code != http.StatusNoContent {
		t.Fatalf("administrator resume=%d %s", rec.Code, rec.Body)
	}
	if _, ok := rig.st.ResolveAPIKey(full); !ok {
		t.Fatal("administrator resume did not take effect")
	}
}
