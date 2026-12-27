package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/store"
)

func TestTenantLocalAccountLoginAndMembershipIsolation(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	admin, ok := rig.st.VerifyUser("admin", testPassword)
	if !ok {
		t.Fatal("bootstrap credentials rejected")
	}
	other, err := rig.st.CreateTenant("research", "Research", admin.ID, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	switchResponse := rig.do(rig.session, http.MethodPost, "/api/v1/auth/tenant/switch", `{"tenant_id":`+stringID(other.ID)+`}`)
	otherAdmin := localAccountLoginToken(t, switchResponse)
	fresh := rig.do("", http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"`+testPassword+`"}`)
	selectDefault := rig.do(localAccountLoginToken(t, fresh), http.MethodPost, "/api/v1/auth/tenant/switch", `{"tenant_id":1}`)
	defaultAdmin := localAccountLoginToken(t, selectDefault)

	const route = "/api/v1/tenant/local-accounts"
	const leftBody = `{"username":"analyst","password":"cloud glass northern field","role":"tenant_viewer"}`
	const rightBody = `{"username":"analyst","password":"rain river quiet forest","role":"tenant_operator"}`
	left := rig.do(defaultAdmin, http.MethodPost, route, leftBody)
	right := rig.do(otherAdmin, http.MethodPost, route, rightBody)
	if left.Code != http.StatusCreated || right.Code != http.StatusCreated {
		t.Fatalf("create account status: %d %s; %d %s", left.Code, left.Body, right.Code, right.Body)
	}
	leftUser := localAccountMemberID(t, left, "tenant_viewer")
	rightUser := localAccountMemberID(t, right, "tenant_operator")
	if leftUser == rightUser {
		t.Fatal("same username in the two tenants resolved to one account")
	}
	for _, attempt := range []struct {
		auth, body string
		status     int
	}{
		{defaultAdmin, leftBody, http.StatusConflict},
		{defaultAdmin, `{"username":"analyst","password":"cloud glass northern field","role":"tenant_viewer","tenant_id":2}`, http.StatusBadRequest},
		{"", leftBody, http.StatusUnauthorized},
	} {
		if rec := rig.do(attempt.auth, http.MethodPost, route, attempt.body); rec.Code != attempt.status {
			t.Errorf("account creation status=%d want=%d: %s", rec.Code, attempt.status, rec.Body)
		}
	}
	for _, login := range []struct {
		tenant, password string
		id               uint
	}{
		{"default", "cloud glass northern field", leftUser},
		{"research", "rain river quiet forest", rightUser},
		{"research", "cloud glass northern field", 0},
		{"", "cloud glass northern field", 0},
	} {
		rec := rig.do("", http.MethodPost, "/api/v1/auth/login", `{"username":"analyst","password":"`+login.password+`","tenant":"`+login.tenant+`"}`)
		if login.id == 0 {
			if rec.Code != http.StatusUnauthorized || strings.TrimSpace(rec.Body.String()) != `{"code":"INVALID_CREDENTIALS","error":"invalid username or password"}` {
				t.Errorf("wrong namespace login=%d %s", rec.Code, rec.Body)
			}
			continue
		}
		var wire struct {
			User struct {
				ID   uint
				Role string
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &wire); err != nil || wire.User.ID != login.id || wire.User.Role != "user" {
			t.Fatalf("wrong login identity for %s: %d", login.tenant, rec.Code)
		}
		token := localAccountLoginToken(t, rec)
		if denied := rig.do(token, http.MethodPost, route, leftBody); denied.Code != http.StatusForbidden {
			t.Errorf("non-admin created a local account: %d", denied.Code)
		}
	}
	if _, err := rig.st.AuthenticateUser("analyst", "cloud glass northern field"); err != store.ErrNotFound {
		t.Errorf("tenant credential entered platform namespace: %v", err)
	}
}

func TestTenantLocalAccountPasswordChangePreservesSameNamePlatformCredentials(t *testing.T) {
	forgotten := false
	rig := newTokenRig(t, func(d *Deps) {
		d.ForgetInitialCredentials = func(string) error { forgotten = true; return nil }
	})
	t.Cleanup(func() { _ = rig.st.Close() })
	const oldPassword = "cloud glass northern field"
	const newPassword = "rain river quiet forest"
	created := rig.do(rig.session, http.MethodPost, "/api/v1/tenant/local-accounts", `{"username":"admin","password":"`+oldPassword+`","role":"tenant_viewer"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create account=%d %s", created.Code, created.Body)
	}
	login := rig.do("", http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"`+oldPassword+`","tenant":"default"}`)
	changed := rig.do(localAccountLoginToken(t, login), http.MethodPost, "/api/v1/auth/password", passwordBody(oldPassword, newPassword))
	if changed.Code != http.StatusOK || forgotten {
		t.Fatalf("same-name password change status=%d bootstrap credentials touched=%v", changed.Code, forgotten)
	}
	if _, ok := rig.st.VerifyUser("admin", testPassword); !ok {
		t.Fatal("tenant password change affected the platform administrator")
	}
	if _, err := rig.st.AuthenticateTenantLocalUser("default", "admin", newPassword); err != nil {
		t.Fatal("tenant login did not accept the replacement password")
	}
}

func localAccountLoginToken(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	res := response.Result()
	defer res.Body.Close()
	var wire struct{ Token string }
	if err := json.NewDecoder(res.Body).Decode(&wire); err != nil || res.StatusCode != http.StatusOK || wire.Token == "" {
		t.Fatalf("could not establish session: HTTP %d", res.StatusCode)
	}
	return wire.Token
}

func localAccountMemberID(t *testing.T, response *httptest.ResponseRecorder, wantRole string) uint {
	t.Helper()
	res := response.Result()
	defer res.Body.Close()
	var row map[string]json.RawMessage
	if err := json.NewDecoder(res.Body).Decode(&row); err != nil || len(row) != 6 || string(row["username"]) != `"analyst"` ||
		string(row["role"]) != `"`+wantRole+`"` || string(row["status"]) != `"active"` || string(row["version"]) != "1" || len(row["created_at"]) == 0 {
		t.Fatalf("unexpected account metadata contract: %v", err)
	}
	var id uint
	if err := json.Unmarshal(row["user_id"], &id); err != nil || id == 0 {
		t.Fatalf("missing account identifier: %v", err)
	}
	return id
}
