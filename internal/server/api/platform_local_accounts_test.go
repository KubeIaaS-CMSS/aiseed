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

func TestPlatformLocalAccountStatusWireAndIsolation(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	const reason = "account access review"
	const accounts = "/api/v1/platform/tenants/1/local-accounts"
	const pwd = "cloud glass northern field"
	created := rig.do(rig.session, http.MethodPost, "/api/v1/tenant/local-accounts", `{"username":"analyst","password":"`+pwd+`","role":"tenant_viewer"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create local account: %d %s", created.Code, created.Body)
	}
	userID := localAccountMemberID(t, created, store.TenantRoleViewer)
	update := fmt.Sprintf("%s/%d", accounts, userID)
	const login = `{"tenant":"default","username":"analyst","password":"` + pwd + `"}`
	session := localAccountLoginToken(t, rig.do("", http.MethodPost, "/api/v1/auth/login", login))
	readProof := platformTestCapability(t, rig.h, rig.session, auth.PlatformTenantAccountsRead, 1, reason)
	writeProof := platformTestCapability(t, rig.h, rig.session, auth.PlatformTenantAccountStatus, 1, reason)
	other, err := rig.st.CreateTenant("isolated-accounts", "Isolated accounts", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	otherProof := platformTestCapability(t, rig.h, rig.session, auth.PlatformTenantAccountStatus, other.ID, reason)
	actorToken, _, err := rig.st.CreatePlatformTokenForTenant(1, 1, "non-session admin", store.PlatformTokenAllWrite, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path, proof, caller, body string
		status                            int
	}{
		{http.MethodGet, accounts, "", "", "", 401},
		{http.MethodGet, accounts, "", rig.session, "", 403},
		{http.MethodGet, accounts, readProof, session, "", 403},
		{http.MethodGet, accounts, readProof, actorToken, "", 403},
		{http.MethodGet, accounts + "?after=abc", readProof, rig.session, "", 400},
		{http.MethodPost, accounts, readProof, rig.session, "{}", 405},
		{http.MethodPatch, update, readProof, rig.session, `{"status":"locked"}`, 403},
		{http.MethodPatch, update, otherProof, rig.session, `{"status":"locked"}`, 403},
		{http.MethodPatch, update, writeProof, rig.session, `{"status":"invalid"}`, 400},
		{http.MethodPatch, update, writeProof, rig.session, `{"status":"locked","tenant_id":1}`, 400},
		{http.MethodPatch, accounts + "/1", writeProof, rig.session, `{"status":"locked"}`, 404},
		{http.MethodPatch, fmt.Sprintf("/api/v1/platform/tenants/%d/local-accounts/%d", other.ID, userID), otherProof, rig.session, `{"status":"locked"}`, 404},
	} {
		res := platformTestRequest(rig.h, tc.caller, tc.proof, tc.method, tc.path, tc.body, reason)
		if res.Code != tc.status {
			t.Errorf("%s %s returned %d, want %d: %s", tc.method, tc.path, res.Code, tc.status, res.Body)
		}
	}
	read := func(status string) {
		t.Helper()
		res := platformTestRequest(rig.h, rig.session, readProof, http.MethodGet, accounts, "", reason)
		want := fmt.Sprintf(`{"items":[{"user_id":%d,"username":"analyst","status":%q}],"statuses":["active","suspended","locked"]}`, userID, status)
		if res.Code != http.StatusOK || strings.TrimSpace(res.Body.String()) != want || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("account list: status=%d body=%s", res.Code, res.Body)
		}
	}
	read("active")
	for _, status := range []string{"locked", "active"} {
		res := platformTestRequest(rig.h, rig.session, writeProof, http.MethodPatch, update, fmt.Sprintf(`{"status":%q}`, status), reason)
		if res.Code != http.StatusNoContent || res.Body.Len() != 0 {
			t.Fatalf("update to %s: status=%d body=%s", status, res.Code, res.Body)
		}
		read(status)
		if stale := rig.do(session, http.MethodGet, "/api/v1/auth/me", ""); stale.Code != http.StatusUnauthorized {
			t.Fatalf("%s account reused old session: %d", status, stale.Code)
		}
		fresh := rig.do("", http.MethodPost, "/api/v1/auth/login", login)
		if status == "locked" && (fresh.Code != http.StatusUnauthorized || !strings.Contains(fresh.Body.String(), `"code":"INVALID_CREDENTIALS"`)) {
			t.Fatal("locked account could log in or disclosed its status")
		}
		if status == "active" {
			_ = localAccountLoginToken(t, fresh)
		}
	}
	var audits []store.AuditEvent
	if err := rig.st.DB().Where("action = ?", "platform.account.status").Order("id").Find(&audits).Error; err != nil || len(audits) != 2 {
		t.Fatalf("status audit count=%d err=%v", len(audits), err)
	}
	for i, event := range audits {
		var details struct{ Status string }
		if err := json.Unmarshal([]byte(event.Details), &details); err != nil || details.Status != []string{"locked", "active"}[i] ||
			event.TargetTenantID == nil || *event.TargetTenantID != 1 || event.ResourceID != stringID(userID) || event.Reason != reason || event.CorrelationID != "platform-operation-test" {
			t.Fatalf("unexpected account audit: %+v", event)
		}
	}
}
