package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestPlatformTokenRejectsUnknownExpiryFields(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	const path = "/api/v1/platform-tokens"
	for _, body := range []string{
		`{"name":"typo","expires_ats":"2030-01-01T00:00:00Z"}`,
		`{"name":"typo","expires_in_day":7}`,
	} {
		rec := rig.do(rig.session, http.MethodPost, path, body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"FIELD_INVALID"`) {
			t.Errorf("unknown expiry field: status %d, want 400 FIELD_INVALID", rec.Code)
		}
	}
	list := rig.do(rig.session, http.MethodGet, path, "")
	var out struct {
		Total int `json:"total"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &out); err != nil || list.Code != http.StatusOK || out.Total != 0 {
		t.Fatalf("rejected requests must not create tokens: %d %s", list.Code, list.Body)
	}
}

func TestPlatformTokenAbsoluteExpiryWire(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	const path = "/api/v1/platform-tokens"
	deadline := time.Now().In(time.FixedZone("UTC+8", 8*60*60)).Truncate(time.Second).Add(24 * time.Hour)
	for _, body := range []string{
		`{"name":"invalid","expires_at":"2030-01-01"}`,
		`{"name":"invalid","expires_at":"2000-01-01T00:00:00Z"}`,
		`{"name":"invalid","expires_at":"9999-01-01T00:00:00Z"}`,
		`{"name":"invalid","expires_at":7}`,
		`{"name":"invalid","expires_at":"` + deadline.Format(time.RFC3339) + `","expires_in_days":0}`,
		`{"name":"invalid","expires_at":null,"expires_in_days":null}`,
	} {
		rec := rig.do(rig.session, http.MethodPost, path, body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"PLATFORM_TOKEN_EXPIRY_INVALID"`) ||
			!strings.Contains(rec.Body.String(), fmt.Sprintf(`"max":%d`, store.MaxTokenExpiryDays)) {
			t.Fatalf("bad deadline %s: %d %s", body, rec.Code, rec.Body)
		}
	}
	created := rig.do(rig.session, http.MethodPost, path, `{"name":"calendar","expires_at":"`+deadline.Format(time.RFC3339)+`"}`)
	want := `"expires_at":"` + deadline.UTC().Format(time.RFC3339) + `"`
	if created.Code != http.StatusCreated || !strings.Contains(created.Body.String(), want) {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	list := rig.do(rig.session, http.MethodGet, path, "")
	var out struct {
		Total        int                  `json:"total"`
		ExpiryPolicy map[string]time.Time `json:"expiry_policy"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &out); err != nil || list.Code != http.StatusOK ||
		out.Total != 1 || !strings.Contains(list.Body.String(), want) || len(out.ExpiryPolicy) != 2 ||
		out.ExpiryPolicy["max_inclusive"].Sub(out.ExpiryPolicy["min_exclusive"]) != 3650*24*time.Hour {
		t.Fatalf("list: %d %s", list.Code, list.Body)
	}
}

func TestPlatformTokenRenewalAPI(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(2 * time.Hour)
	next := now.Add(48 * time.Hour)
	created := rig.do(rig.session, http.MethodPost, "/api/v1/platform-tokens", fmt.Sprintf(`{"name":"renewable","scope":"write","expires_at":%q}`, old.Format(time.RFC3339)))
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	var made struct {
		Token string `json:"token"`
		Item  struct {
			ID uint `json:"id"`
		} `json:"item"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &made); err != nil || made.Token == "" || made.Item.ID == 0 {
		t.Fatalf("created token: %d %s", created.Code, created.Body)
	}
	path := fmt.Sprintf("/api/v1/platform-tokens/%d/expiry", made.Item.ID)
	body := fmt.Sprintf(`{"expires_at":%q}`, next.Format(time.RFC3339))
	update := func(bearer, payload string, status int, code string) {
		t.Helper()
		rec := rig.do(bearer, http.MethodPut, path, payload)
		if rec.Code != status || (code != "" && !strings.Contains(rec.Body.String(), `"code":"`+code+`"`)) || (status == http.StatusNoContent && rec.Body.Len() != 0) {
			t.Fatalf("renew %s: %d %s, want %d %s", payload, rec.Code, rec.Body, status, code)
		}
		if code == ErrorPlatformTokenExpiryInvalid && !strings.Contains(rec.Body.String(), fmt.Sprintf(`"max":%d`, store.MaxTokenExpiryDays)) {
			t.Fatalf("renew %s: expiry refusal must carry the max param: %s", payload, rec.Body)
		}
	}
	if rec := rig.do("", http.MethodPut, path, body); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous renewal: %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(rig.session, http.MethodPut, path, `{"expires_in_days":1}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"FIELD_INVALID"`) {
		t.Fatalf("unknown renewal field: %d %s", rec.Code, rec.Body)
	}
	update(rig.session, fmt.Sprintf(`{"expires_at":%q,"confirm_expired":true}`, next.Format(time.RFC3339)), http.StatusConflict, ErrorPlatformTokenExpiryState)
	update(rig.session, fmt.Sprintf(`{"expires_at":%q}`, old.Format(time.RFC3339)), http.StatusBadRequest, ErrorPlatformTokenExpiryInvalid)
	update(rig.session, body, http.StatusNoContent, "")
	if _, _, ok := rig.st.VerifyPlatformToken(made.Token); !ok {
		t.Fatal("original platform token did not remain valid after renewal")
	}
	var listed dto.PlatformTokenList
	if rec := rig.do(rig.session, http.MethodGet, "/api/v1/platform-tokens", ""); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &listed) != nil || len(listed.Items) != 1 {
		t.Fatalf("list after renewal: %d %s", rec.Code, rec.Body)
	}
	if listed.Items[0].ID != made.Item.ID || listed.Items[0].RenewExpiry == nil || !listed.Items[0].ExpiresAt.Equal(next) || listed.Items[0].RenewExpiry.RequiresConfirmation {
		t.Fatalf("renewed item: %+v", listed.Items[0])
	}

	if err := rig.st.DB().Model(&store.PlatformToken{}).Where("id = ?", made.Item.ID).Update("expires_at", now.Add(-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	var expired dto.PlatformTokenList
	if rec := rig.do(rig.session, http.MethodGet, "/api/v1/platform-tokens", ""); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &expired) != nil || expired.Items[0].RenewExpiry == nil || !expired.Items[0].RenewExpiry.RequiresConfirmation {
		t.Fatalf("expired item does not require confirmation: %d %s", rec.Code, rec.Body)
	}
	update(rig.session, body, http.StatusConflict, ErrorPlatformTokenExpiryState)
	update(rig.session, fmt.Sprintf(`{"expires_at":%q,"confirm_expired":true}`, next.Format(time.RFC3339)), http.StatusNoContent, "")
	update(rig.session, fmt.Sprintf(`{"expires_at":%q,"confirm_expired":true}`, next.Format(time.RFC3339)), http.StatusConflict, ErrorPlatformTokenExpiryState)

	_, permanentRow, err := rig.st.CreatePlatformToken(1, "permanent", store.PlatformTokenRead, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rec := rig.do(rig.session, http.MethodPut, fmt.Sprintf("/api/v1/platform-tokens/%d/expiry", permanentRow.ID), body); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"PLATFORM_TOKEN_EXPIRY_STATE"`) {
		t.Fatalf("unknown token: %d %s", rec.Code, rec.Body)
	}
}

// tokenRig is a router over a real store with an admin, a login session for
// them, and a helper that sends a request with any bearer value.
type tokenRig struct {
	t       *testing.T
	h       http.Handler
	st      *store.Store
	session string
}

func newTokenRig(t *testing.T, with ...func(*Deps)) *tokenRig {
	t.Helper()
	st, err := store.Open("file:"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := st.EnsureAdmin("admin", "aiseed-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	admin, ok := st.VerifyUser("admin", "aiseed-test-password-2026")
	if !ok {
		t.Fatal("no admin")
	}
	signer, err := auth.NewTokenSigner("platform-token-test-secret", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	session, err := managementSessionTestToken(t, st, signer, auth.Claims{UserID: admin.ID, Username: admin.Username, Role: admin.Role})
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{AuthSigner: signer, Store: st, AI: &fakeAI{available: true}, SchedulingActivity: replayActivity{st}}
	for _, f := range with {
		f(&deps)
	}
	return &tokenRig{t: t, h: Router(deps), st: st, session: session}
}

func (r *tokenRig) do(bearer, method, path, body string) *httptest.ResponseRecorder {
	r.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

func (r *tokenRig) mint(scope string) string {
	r.t.Helper()
	rec := r.do(r.session, "POST", "/api/v1/platform-tokens", `{"name":"t-`+scope+`","scope":"`+scope+`"}`)
	if rec.Code != http.StatusCreated {
		r.t.Fatalf("mint %s: %d %s", scope, rec.Code, rec.Body)
	}
	var out struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out.Token
}

func TestPlatformTokenCreateWireAndValidation(t *testing.T) {
	rig := newTokenRig(t)
	rec := rig.do(rig.session, "POST", "/api/v1/platform-tokens", `{"name":" ci "}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	token, _ := created["token"].(string)
	item, _ := created["item"].(map[string]any)
	if len(created) != 2 || !strings.HasPrefix(token, "gwp_") || item == nil {
		t.Fatalf("created = %s", rec.Body)
	}
	if item["name"] != "ci" || item["scope"] != "read" || item["prefix"] != token[:12] || item["expires_at"] != nil || item["last_used_at"] != nil || item["created_at"] == nil || item["id"] == nil || len(item) != 7 {
		t.Fatalf("item = %v", item)
	}
	rec = rig.do(rig.session, "POST", "/api/v1/platform-tokens", `{"name":"week","scope":"write","expires_in_days":7}`)
	var week struct {
		Item struct {
			ExpiresAt time.Time `json:"expires_at"`
		} `json:"item"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &week)
	// The handler counts the days in UTC, and so must this: a local AddDate
	// over a daylight-saving change lands an hour away from the UTC one, which
	// made the test fail on a host in such a zone (America/Chicago, a week
	// before 11-01) while the token was correct.
	if rec.Code != http.StatusCreated || week.Item.ExpiresAt.Sub(time.Now().UTC().AddDate(0, 0, 7)).Abs() > time.Minute {
		t.Fatalf("expiring token: %d %s", rec.Code, rec.Body)
	}

	list := rig.do(rig.session, "GET", "/api/v1/platform-tokens", "")
	var page struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &page); err != nil || page.Total != 2 || page.Items[0]["name"] != "week" || strings.Contains(list.Body.String(), token) {
		t.Fatalf("list = %s", list.Body)
	}

	for body, want := range map[string]string{
		`{"name":"x","scope":"admin"}`:          `{"code":"PLATFORM_TOKEN_SCOPE_INVALID","error":"unknown platform token scope","params":{"scope":"admin"}}`,
		`{"name":"  "}`:                         `"code":"PLATFORM_TOKEN_NAME_INVALID"`,
		`{"name":"x","expires_in_days":-1}`:     `"code":"PLATFORM_TOKEN_EXPIRY_INVALID"`,
		`{"name":"x","expires_in_days":100000}`: `"code":"PLATFORM_TOKEN_EXPIRY_INVALID"`,
		`not json`:                              `"code":"FIELD_INVALID"`,
	} {
		rec := rig.do(rig.session, "POST", "/api/v1/platform-tokens", body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := rig.do("", "GET", "/api/v1/platform-tokens", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous list: %d", rec.Code)
	}
}

func TestPlatformTokenNameUTF8ByteBoundary(t *testing.T) {
	rig := newTokenRig(t)
	for _, tc := range []struct {
		name   string
		status int
	}{
		{strings.Repeat("a", 128), http.StatusCreated},
		{strings.Repeat("a", 129), http.StatusBadRequest},
		{strings.Repeat("中", 42) + "ab", http.StatusCreated},
		{strings.Repeat("中", 43), http.StatusBadRequest},
	} {
		body, err := json.Marshal(map[string]string{"name": " " + tc.name + " "})
		if err != nil {
			t.Fatal(err)
		}
		rec := rig.do(rig.session, "POST", "/api/v1/platform-tokens", string(body))
		if rec.Code != tc.status {
			t.Fatalf("%d bytes: status %d, want %d", len(tc.name), rec.Code, tc.status)
		}
		if tc.status == http.StatusBadRequest {
			if !strings.Contains(rec.Body.String(), `"code":"PLATFORM_TOKEN_NAME_INVALID"`) || !strings.Contains(rec.Body.String(), "UTF-8 bytes") {
				t.Fatalf("byte-limit error must identify its unit: %s", rec.Body)
			}
		} else {
			var result struct {
				Item struct {
					Name string `json:"name"`
				} `json:"item"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.Item.Name != tc.name {
				t.Fatal("name trim changed the boundary value")
			}
		}
	}
}

// A read token reads; a write token does what its user may; neither manages
// tokens; a revoked or made-up token is no one.
func TestPlatformTokenScopes(t *testing.T) {
	rig := newTokenRig(t)
	read, write := rig.mint("read"), rig.mint("write")

	if rec := rig.do(read, "GET", "/api/v1/nodes", ""); rec.Code != http.StatusOK {
		t.Fatalf("read token GET: %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(read, "GET", "/api/v1/auth/me", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"username":"admin"`) {
		t.Fatalf("read token /auth/me: %d %s", rec.Code, rec.Body)
	}
	rec := rig.do(read, "POST", "/api/v1/apikeys", `{"name":"x"}`)
	if rec.Code != http.StatusForbidden || strings.TrimSpace(rec.Body.String()) != `{"code":"PLATFORM_TOKEN_READ_ONLY","error":"a read token can only read","params":{"scope":"read"}}` {
		t.Fatalf("read token POST: %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(read, "PUT", "/api/v1/mcp/settings", `{"enabled":true}`); rec.Code != http.StatusForbidden {
		t.Fatalf("read token PUT: %d", rec.Code)
	}
	if rec := rig.do(write, "POST", "/api/v1/apikeys", `{"name":"x"}`); rec.Code != http.StatusCreated {
		t.Fatalf("write token POST: %d %s", rec.Code, rec.Body)
	}
	// The admin route takes the token's user's role.
	if rec := rig.do(write, "PUT", "/api/v1/mcp/settings", `{"enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("write token admin route: %d %s", rec.Code, rec.Body)
	}
	for _, tok := range []string{read, write} {
		if rec := rig.do(tok, "POST", "/api/v1/auth/activity", ""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"code":"PLATFORM_TOKEN_NOT_ALLOWED"`) {
			t.Fatalf("platform token cannot renew a login session: %d %s", rec.Code, rec.Body)
		}
		if rec := rig.do(tok, "POST", "/api/v1/auth/password", `{"current_password":"x","new_password":"Tiger#Lake9"}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"code":"PLATFORM_TOKEN_NOT_ALLOWED"`) {
			t.Fatalf("platform token cannot change the password: %d %s", rec.Code, rec.Body)
		}
		for _, m := range []string{"GET", "POST"} {
			rec := rig.do(tok, m, "/api/v1/platform-tokens", `{"name":"escalate","scope":"write"}`)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"code":"PLATFORM_TOKEN_NOT_ALLOWED"`) {
				t.Fatalf("token %s /platform-tokens: %d %s", m, rec.Code, rec.Body)
			}
		}
		if rec := rig.do(tok, "DELETE", "/api/v1/platform-tokens/1", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("token revoke: %d", rec.Code)
		}
	}
	if rec := rig.do("gwp_"+strings.Repeat("A", 43), "GET", "/api/v1/nodes", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("made-up token: %d", rec.Code)
	}

	var page struct {
		Items []struct {
			ID         uint       `json:"id"`
			Scope      string     `json:"scope"`
			LastUsedAt *time.Time `json:"last_used_at"`
		} `json:"items"`
	}
	_ = json.Unmarshal(rig.do(rig.session, "GET", "/api/v1/platform-tokens", "").Body.Bytes(), &page)
	var readID uint
	for _, it := range page.Items {
		if it.LastUsedAt == nil {
			t.Fatalf("a used token has no last_used_at: %+v", it)
		}
		if it.Scope == "read" {
			readID = it.ID
		}
	}
	if rec := rig.do(rig.session, "DELETE", "/api/v1/platform-tokens/"+jsonUint(readID), ""); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(read, "GET", "/api/v1/nodes", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token: %d", rec.Code)
	}
	if rec := rig.do(rig.session, "DELETE", "/api/v1/platform-tokens/"+jsonUint(readID), ""); rec.Code != http.StatusNotFound {
		t.Fatalf("revoke twice: %d", rec.Code)
	}
	if rec := rig.do(rig.session, "DELETE", "/api/v1/platform-tokens/abc", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("revoke bad id: %d", rec.Code)
	}
}

func TestPlatformTokenRenewalOwnerAndWireContract(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	admin, err := rig.st.AuthenticateUser("admin", "aiseed-test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	owner := store.User{Username: "platform-owner", PasswordHash: admin.PasswordHash, Role: "user"}
	if err := rig.st.DB().Create(&owner).Error; err != nil {
		t.Fatal(err)
	}
	if err := rig.st.EnsureDefaultMembership(&owner); err != nil {
		t.Fatal(err)
	}
	login := rig.do("", "POST", "/api/v1/auth/login", `{"username":"platform-owner","password":"aiseed-test-password-2026"}`)
	var session struct{ Token string }
	if login.Code != 200 || json.Unmarshal(login.Body.Bytes(), &session) != nil || session.Token == "" {
		t.Fatal("owner login failed")
	}
	old := time.Now().UTC().Truncate(time.Second).Add(24 * time.Hour)
	next := old.Add(24 * time.Hour)
	full, row, err := rig.st.CreatePlatformToken(owner.ID, "owned", store.PlatformTokenWrite, &old)
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/platform-tokens/%d/expiry", row.ID)
	body := fmt.Sprintf(`{"expires_at":%q,"confirm_expired":false}`, next.Format(time.RFC3339))
	for _, tc := range []struct {
		name, credential, method, path, body, code string
		status                                     int
	}{
		{"anonymous", "", "PUT", path, body, "AUTHENTICATION_REQUIRED", 401},
		{"admin cannot renew another owner's token", rig.session, "PUT", path, body, ErrorPlatformTokenIDInvalid, 404},
		{"write token cannot renew itself", full, "PUT", path, body, ErrorPlatformTokenNotAllowed, 403},
		{"read token cannot renew", rig.mint("read"), "PUT", path, body, ErrorPlatformTokenNotAllowed, 403},
		{"missing", session.Token, "PUT", "/api/v1/platform-tokens/999999/expiry", body, ErrorPlatformTokenIDInvalid, 404},
		{"invalid id", session.Token, "PUT", "/api/v1/platform-tokens/abc/expiry", body, ErrorPlatformTokenIDInvalid, 400},
		{"wrong method", session.Token, "POST", path, body, "", 405},
		{"missing expiry", session.Token, "PUT", path, `{}`, ErrorPlatformTokenExpiryInvalid, 400},
		{"null expiry", session.Token, "PUT", path, `{"expires_at":null}`, ErrorPlatformTokenExpiryInvalid, 400},
		{"invalid expiry", session.Token, "PUT", path, `{"expires_at":"tomorrow"}`, ErrorPlatformTokenExpiryInvalid, 400},
		{"too late", session.Token, "PUT", path, `{"expires_at":"9999-01-01T00:00:00Z"}`, ErrorPlatformTokenExpiryInvalid, 400},
		{"unknown field", session.Token, "PUT", path, `{"expires_in_days":7}`, "FIELD_INVALID", 400},
		{"wrong confirm type", session.Token, "PUT", path, `{"confirm_expired":"true"}`, "FIELD_INVALID", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := rig.do(tc.credential, tc.method, tc.path, tc.body)
			if rec.Code != tc.status || (tc.code != "" && !strings.Contains(rec.Body.String(), `"code":"`+tc.code+`"`)) {
				t.Fatalf("status=%d body=%s, want %d %s", rec.Code, rec.Body, tc.status, tc.code)
			}
		})
	}
	rec := rig.do(session.Token, "GET", "/api/v1/platform-tokens", "")
	var list struct {
		Items        []map[string]any `json:"items"`
		ExpiryPolicy map[string]any   `json:"expiry_policy"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Items) != 1 {
		t.Fatal("owner list failed")
	}
	item := list.Items[0]
	policy, ok := item["renew_expiry"].(map[string]any)
	if !ok || len(item) != 9 || len(policy) != 3 || policy["min_exclusive"] != old.Format(time.RFC3339) ||
		policy["max_inclusive"] != list.ExpiryPolicy["max_inclusive"] || policy["requires_confirmation"] != false || strings.Contains(rec.Body.String(), full) {
		t.Fatal("unexpected renewal wire shape or secret disclosure")
	}
	var decoded dto.PlatformToken
	encoded, err := json.Marshal(item)
	if err != nil || json.Unmarshal(encoded, &decoded) != nil {
		t.Fatal("cannot decode item")
	}
	assertJSONValues(t, marshalJSONObject(t, decoded), item)
	if renewed := rig.do(session.Token, "PUT", path, body); renewed.Code != 204 || renewed.Body.Len() != 0 {
		t.Fatalf("owner renewal: %d %s", renewed.Code, renewed.Body)
	}
	if got, _, ok := rig.st.VerifyPlatformToken(full); !ok || !got.ExpiresAt.Equal(next) || got.Scope != row.Scope {
		t.Fatal("original credential did not retain its scope and new deadline")
	}
	if deleted := rig.do(session.Token, "DELETE", fmt.Sprintf("/api/v1/platform-tokens/%d", row.ID), ""); deleted.Code != 204 {
		t.Fatal("revoke failed")
	}
	if rec := rig.do(session.Token, "PUT", path, body); rec.Code != 404 {
		t.Fatalf("revoked token renewed: %d", rec.Code)
	}
}

func TestPlatformTokenRenewalRefreshesReminders(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	deadline := time.Now().UTC().Add(4 * tokenNoticeDay).Truncate(time.Second)
	created := rig.do(rig.session, "POST", "/api/v1/platform-tokens", fmt.Sprintf(`{"name":"reminder","expires_at":%q}`, deadline.Format(time.RFC3339)))
	var made dto.PlatformTokenCreated
	if created.Code != 201 || json.Unmarshal(created.Body.Bytes(), &made) != nil {
		t.Fatal("create failed")
	}
	getNotices := func() dto.NoticeList {
		t.Helper()
		rec := rig.do(rig.session, "GET", "/api/v1/notices", "")
		var list dto.NoticeList
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &list) != nil {
			t.Fatal("notices failed")
		}
		return list
	}
	before := getNotices()
	if len(before.Notices) != 1 || before.Unread != 1 {
		t.Fatal("missing initial reminder")
	}
	oldID := before.Notices[0].ID
	if rec := rig.do(rig.session, "POST", "/api/v1/notices/read", fmt.Sprintf(`{"ids":[%q]}`, oldID)); rec.Code != 204 {
		t.Fatal("read failed")
	}
	if getNotices().Unread != 0 {
		t.Fatal("notice not marked read")
	}
	for _, hours := range []int{12, 72} {
		next := deadline.Add(time.Duration(hours) * time.Hour)
		rec := rig.do(rig.session, "PUT", fmt.Sprintf("/api/v1/platform-tokens/%d/expiry", made.Item.ID), fmt.Sprintf(`{"expires_at":%q}`, next.Format(time.RFC3339)))
		if rec.Code != 204 {
			t.Fatalf("renew: %d %s", rec.Code, rec.Body)
		}
		list := getNotices()
		if hours == 12 {
			if len(list.Notices) != 1 || list.Unread != 1 || list.Notices[0].ID == oldID || list.Notices[0].TokenExpiry.ThresholdDays != 5 {
				t.Fatal("renewal kept the old reminder read state")
			}
		} else if len(list.Notices) != 0 || list.Unread != 0 {
			t.Fatal("renewal retained an obsolete reminder")
		}
	}
	var dashboard dto.DashboardSummary
	rec := rig.do(rig.session, "GET", "/api/v1/dashboard/summary", "")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &dashboard) != nil || len(dashboard.ExpiringTokens) != 0 {
		t.Fatal("renewal retained an obsolete overview attention item")
	}
}
