package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/store"
)

func TestTenantInvitationManagementWireAndIsolation(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	admin, ok := rig.st.VerifyUser("admin", testPassword)
	if !ok {
		t.Fatal("bootstrap credentials rejected")
	}
	const password = "cloud glass northern field"
	userID := localAccountMemberID(t, rig.do(rig.session, http.MethodPost, "/api/v1/tenant/local-accounts",
		`{"username":"analyst","password":"`+password+`","role":"tenant_viewer"}`), "tenant_viewer")
	user := localAccountLoginToken(t, rig.do("", http.MethodPost, "/api/v1/auth/login",
		`{"username":"analyst","password":"`+password+`","tenant":"default"}`))
	target, err := rig.st.CreateTenant("invite-target", "Invite target", admin.ID, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	issuer := localAccountLoginToken(t, rig.do(rig.session, http.MethodPost, "/api/v1/auth/tenant/switch",
		`{"tenant_id":`+stringID(target.ID)+`}`))
	home := localAccountLoginToken(t, rig.do("", http.MethodPost, "/api/v1/auth/login",
		`{"username":"admin","password":"`+testPassword+`"}`))
	home = localAccountLoginToken(t, rig.do(home, http.MethodPost, "/api/v1/auth/tenant/switch", `{"tenant_id":1}`))
	const route = "/api/v1/tenant/invitations"
	const accept = route + "/accept"
	body := `{"recipient_user_id":` + stringID(userID) + `,"role":"tenant_operator"}`
	ownerToken, _, err := rig.st.CreatePlatformTokenForTenant(admin.ID, target.ID, "non-session admin", store.PlatformTokenAllWrite, nil)
	if err != nil {
		t.Fatal(err)
	}
	check := func(rec *httptest.ResponseRecorder, code int) {
		t.Helper()
		if rec.Code != code {
			t.Fatalf("invitation HTTP status=%d want=%d", rec.Code, code)
		}
	}
	check(rig.do("", http.MethodPost, route, body), http.StatusUnauthorized)
	check(rig.do(user, http.MethodPost, route, body), http.StatusForbidden)
	check(rig.do(user, http.MethodGet, route, ""), http.StatusForbidden)
	check(rig.do(ownerToken, http.MethodGet, route, ""), http.StatusForbidden)
	check(rig.do(ownerToken, http.MethodPost, route, body), http.StatusForbidden)
	check(rig.do(issuer, http.MethodGet, route+"?after=-1", ""), http.StatusBadRequest)
	check(rig.do(issuer, http.MethodPost, route, `{"username":"analyst","role":"tenant_viewer"}`), http.StatusBadRequest)
	check(rig.do(issuer, http.MethodPost, "/api/v1/tenant/members", `{"username":"analyst","role":"tenant_viewer"}`), http.StatusMethodNotAllowed)
	check(rig.do(user, http.MethodPost, accept, `{"code":"too-short"}`), http.StatusBadRequest)
	makeInvite := func() (uint, string) {
		t.Helper()
		rec := rig.do(issuer, http.MethodPost, route, body)
		check(rec, http.StatusCreated)
		var wire map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &wire); err != nil || len(wire) != 6 ||
			string(wire["recipient_user_id"]) != stringID(userID) ||
			string(wire["tenant_id"]) != stringID(target.ID) || string(wire["role"]) != `"tenant_operator"` ||
			len(wire["expires_at"]) == 0 || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("unexpected invitation wire contract")
		}
		var id uint
		var code string
		if json.Unmarshal(wire["id"], &id) != nil || json.Unmarshal(wire["code"], &code) != nil || id == 0 || len(code) != 64 {
			t.Fatal("missing invitation ID or code")
		}
		return id, code
	}
	revokeID, revokedCode := makeInvite()
	id, code := makeInvite()
	if _, err := rig.st.TenantMembershipForUser(userID, target.ID); err != store.ErrNotFound {
		t.Fatalf("membership created before consent: %v", err)
	}
	list := rig.do(issuer, http.MethodGet, route+"?after="+stringID(revokeID), "")
	check(list, http.StatusOK)
	var listed struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	if json.Unmarshal(list.Body.Bytes(), &listed) != nil || len(listed.Items) != 1 ||
		len(listed.Items[0]) != 5 || string(listed.Items[0]["id"]) != stringID(id) || strings.Contains(list.Body.String(), code) {
		t.Fatal("invitation list violated the cursor or exposed a credential")
	}
	if other := rig.do(home, http.MethodGet, route, ""); other.Code != http.StatusOK || strings.TrimSpace(other.Body.String()) != `{"items":[]}` {
		t.Fatal("other tenant could read invitations")
	}
	check(rig.do(home, http.MethodDelete, route+"/"+stringID(id), ""), http.StatusNotFound)
	check(rig.do(issuer, http.MethodDelete, route+"/"+stringID(revokeID), ""), http.StatusNoContent)
	removed := rig.do(user, http.MethodPost, accept, `{"code":"`+revokedCode+`"}`)
	foreign := rig.do(home, http.MethodPost, accept, `{"code":"`+code+`"}`)
	if foreign.Code != http.StatusNotFound || removed.Code != http.StatusNotFound ||
		foreign.Body.String() != removed.Body.String() ||
		strings.TrimSpace(removed.Body.String()) != `{"code":"TENANT_INVITATION_NOT_FOUND","error":"tenant invitation not found"}` {
		t.Fatal("foreign and revoked invitations must have the same response")
	}
	accepted := rig.do(user, http.MethodPost, accept, `{"code":"`+code+`"}`)
	check(accepted, http.StatusCreated)
	if strings.Contains(accepted.Body.String(), code) || !strings.Contains(accepted.Body.String(), `"role":"tenant_operator"`) {
		t.Fatal("unexpected acceptance response")
	}
	check(rig.do(user, http.MethodPost, accept, `{"code":"`+code+`"}`), http.StatusNotFound)
	var event store.AuditEvent
	if err := rig.st.DB().Where("tenant_id = ? AND action = ?", target.ID, "membership.invitation.accept").First(&event).Error; err != nil ||
		event.ActorTenantID != 1 || event.ActorUserID != userID || event.CorrelationID == "" ||
		strings.Contains(string(event.Details), code) || strings.Contains(string(event.Details), store.HashToken(code)) {
		t.Fatal("acceptance audit lacks actor context or contains a credential")
	}
	me := rig.do(user, http.MethodGet, "/api/v1/auth/tenants", "")
	if me.Code != http.StatusOK || !strings.Contains(me.Body.String(), `"active_tenant_id":1`) {
		t.Fatal("acceptance changed the active tenant")
	}
	check(rig.do(user, http.MethodPost, "/api/v1/auth/tenant/switch", `{"tenant_id":`+stringID(target.ID)+`}`), http.StatusOK)
}
