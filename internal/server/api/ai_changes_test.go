package api

import (
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
	"bytes"
	"context"
	"encoding/json"
	"github.com/go-chi/chi/v5"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/aihelper"
)

type changeAI struct {
	*fakeAI
	actions []aihelper.ChangeAction
}

func TestChangeOwnerBindsTenantAndMembershipVersion(t *testing.T) {
	base := identity{claims: auth.Claims{UserID: 7, TenantID: 11, MembershipVersion: 3, SessionID: "session"}}
	otherTenant := base
	otherTenant.claims.TenantID = 12
	otherVersion := base
	otherVersion.claims.MembershipVersion = 4
	if got := changeOwner(base); got == changeOwner(otherTenant) || got == changeOwner(otherVersion) {
		t.Fatalf("change owner omitted tenant or membership version: %q", got)
	}
	token := base
	token.token = &store.PlatformToken{ID: 99}
	if got := changeOwner(token); got == changeOwner(base) || !strings.Contains(got, "tenant:11") || !strings.Contains(got, "membership:3") {
		t.Fatalf("token change owner = %q", got)
	}
}

func (f *changeAI) Ask(ctx context.Context, req aihelper.AskRequest) (aihelper.Result, error) {
	_, err := req.API.(aihelper.APIChanger).Change(ctx, f.actions)
	return aihelper.Result{Answer: "action proposed"}, err
}
func TestAIChangesConfirmExactRequestAndCannotReplay(t *testing.T) {
	ai := &changeAI{fakeAI: &fakeAI{available: true}, actions: []aihelper.ChangeAction{{Method: "POST", Path: "/api/v1/priority-classes", Reason: "user requested", Body: json.RawMessage(`{"name":"assistant-test","value":5}`)}}}
	rig := newTokenRig(t, func(d *Deps) { d.AI = ai })
	defer rig.st.Close()
	ask := rig.do(rig.session, "POST", "/api/v1/ai/ask", `{"task":"ask","question":"create priority","permission_mode":"confirm"}`)
	if ask.Code != 200 {
		t.Fatalf("ask %d %s", ask.Code, ask.Body)
	}
	var out struct {
		Changes []aihelper.ChangeCard `json:"changes"`
	}
	if err := json.Unmarshal(ask.Body.Bytes(), &out); err != nil || len(out.Changes) != 1 {
		t.Fatalf("cards %s err=%v", ask.Body, err)
	}
	card := out.Changes[0]
	if card.Status != "pending" || len(card.Actions) != 1 {
		t.Fatalf("card %+v", card)
	}
	list := rig.do(rig.session, "GET", "/api/v1/priority-classes", "")
	if strings.Contains(list.Body.String(), "assistant-test") {
		t.Fatal("executed before confirmation")
	}
	path := "/api/v1/ai/changes/" + card.ID + "/decision"
	denied := rig.do("", "POST", path, `{"decision":"confirm"}`)
	if denied.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous %d", denied.Code)
	}
	result := rig.do(rig.session, "POST", path, `{"decision":"confirm"}`)
	if result.Code != 200 || !strings.Contains(result.Body.String(), `"status":"done"`) {
		t.Fatalf("confirm %d %s", result.Code, result.Body)
	}
	list = rig.do(rig.session, "GET", "/api/v1/priority-classes", "")
	if !strings.Contains(list.Body.String(), "assistant-test") {
		t.Fatal("confirmation did not persist")
	}
	if rec := rig.do(rig.session, "POST", path, `{"decision":"confirm"}`); rec.Code != http.StatusConflict {
		t.Fatalf("replay %d %s", rec.Code, rec.Body)
	}
}
func TestPlatformTokenImpactScopes(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	for _, scope := range []string{"reversible_write", "all_write"} {
		token := rig.mint(scope)
		name := strings.ReplaceAll(scope, "_", "-")
		if rec := rig.do(token, "POST", "/api/v1/evaluate", `{}`); rec.Code == 403 {
			t.Fatalf("preview denied: %s", rec.Body)
		}
		if rec := rig.do(token, "POST", "/api/v1/priority-classes", `{"name":"`+name+`","value":5}`); rec.Code != 201 {
			t.Fatalf("create %d %s", rec.Code, rec.Body)
		}
		rec := rig.do(token, "DELETE", "/api/v1/priority-classes/"+name, "")
		if (rec.Code == 403) != (scope == "reversible_write") {
			t.Fatalf("delete %s %d %s", scope, rec.Code, rec.Body)
		}
		if rec := rig.do(token, "GET", "/api/v1/ssh-key", ""); rec.Code != 403 {
			t.Fatalf("secret GET %d", rec.Code)
		}
	}
	for _, scope := range []string{"read", "write"} {
		token := rig.mint(scope)
		if rec := rig.do(token, "GET", "/api/v1/kube/clusters/x/manifest", ""); rec.Code != 403 {
			t.Fatalf("legacy secret GET %s %d", scope, rec.Code)
		}
		if scope == "read" {
			if rec := rig.do(token, "POST", "/api/v1/evaluate", `{}`); rec.Code != 403 {
				t.Fatalf("legacy read expanded %d", rec.Code)
			}
		}
	}
}

func TestAssistantDryRunClassificationIsExact(t *testing.T) {
	reader := &aiReader{mux: Router(Deps{}).(*chi.Mux)}
	for _, tc := range []struct {
		path string
		want aihelper.Impact
	}{
		{"/api/v1/deployments/1?dry_run=1", aihelper.Read},
		{"/api/v1/deployments/1", aihelper.Reversible},
		{"/api/v1/deployments/1?dry_run=0", aihelper.Reversible},
		{"/api/v1/deployments/1/replicas?dry_run=1", aihelper.Reversible},
	} {
		_, got := reader.ResolveChange("PUT", tc.path)
		if got != tc.want {
			t.Errorf("%s = %s, want %s", tc.path, got, tc.want)
		}
	}
}

func TestAIChangeAuditOmitsRawRequestAndError(t *testing.T) {
	var logged bytes.Buffer
	mux := chi.NewRouter()
	mux.Post("/api/v1/priority-classes", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "leaked-secret", 400) })
	reader := &aiReader{mux: mux, user: "alice", log: slog.New(slog.NewJSONHandler(&logged, nil))}
	_, body, err := reader.ExecuteChange(context.Background(), aihelper.ChangeAction{Method: "POST", Path: "/api/v1/priority-classes", Pattern: "/api/v1/priority-classes", Impact: aihelper.Reversible, Body: json.RawMessage(`{"description":"leaked-secret"}`)})
	if err != nil || body != nil {
		t.Fatalf("raw failure returned %s %v", body, err)
	}
	if strings.Contains(logged.String(), "leaked-secret") {
		t.Fatal("secret in audit")
	}
	for _, field := range []string{`"user":"alice"`, `"route":"/api/v1/priority-classes"`, `"impact":"reversible"`, `"status":400`} {
		if !strings.Contains(logged.String(), field) {
			t.Fatalf("audit missing %s: %s", field, logged.String())
		}
	}
}

func TestAIChangesIgnoreAndDifferentSessionCannotConfirm(t *testing.T) {
	ai := &changeAI{fakeAI: &fakeAI{available: true}, actions: []aihelper.ChangeAction{{Method: "POST", Path: "/api/v1/priority-classes", Reason: "user requested", Body: json.RawMessage(`{"name":"ignored-test","value":5}`)}}}
	var signer *auth.TokenSigner
	rig := newTokenRig(t, func(d *Deps) { d.AI = ai; signer = d.AuthSigner })
	defer rig.st.Close()
	ask := rig.do(rig.session, "POST", "/api/v1/ai/ask", `{"task":"ask","question":"create","permission_mode":"confirm"}`)
	var out struct {
		Changes []dto.AIChangeCard `json:"changes"`
	}
	if json.Unmarshal(ask.Body.Bytes(), &out) != nil || len(out.Changes) != 1 {
		t.Fatalf("ask %d %s", ask.Code, ask.Body)
	}
	user, _ := rig.st.VerifyUser("admin", "aiseed-test-password-2026")
	other, err := managementSessionTestToken(t, rig.st, signer, auth.Claims{UserID: user.ID, Username: user.Username, Role: user.Role})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/ai/changes/" + out.Changes[0].ID + "/decision"
	if rec := rig.do(other, "POST", path, `{"decision":"confirm"}`); rec.Code != 409 {
		t.Fatalf("other session %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(rig.session, "POST", path, `{"decision":"ignore"}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"status":"ignored"`) {
		t.Fatalf("ignore %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(rig.session, "GET", "/api/v1/priority-classes", ""); strings.Contains(rec.Body.String(), "ignored-test") {
		t.Fatal("ignored action executed")
	}
	if rec := rig.do(rig.session, "POST", path, `{"decision":"confirm"}`); rec.Code != 409 {
		t.Fatal("ignored action replayable")
	}
}

func TestAIChangesReauthenticateRoleAndSessionAtConfirmation(t *testing.T) {
	for _, boundary := range []string{"role", "session", "membership"} {
		t.Run(boundary, func(t *testing.T) {
			ai := &changeAI{fakeAI: &fakeAI{available: true}, actions: []aihelper.ChangeAction{{Method: "POST", Path: "/api/v1/priority-classes", Reason: "create", Body: json.RawMessage(`{"name":"must-not-create","value":5}`)}}}
			rig := newTokenRig(t, func(d *Deps) { d.AI = ai })
			defer rig.st.Close()
			ask := rig.do(rig.session, "POST", "/api/v1/ai/ask", `{"task":"ask","question":"create","permission_mode":"confirm"}`)
			var out struct {
				Changes []dto.AIChangeCard `json:"changes"`
			}
			if json.Unmarshal(ask.Body.Bytes(), &out) != nil || len(out.Changes) != 1 {
				t.Fatalf("ask %d %s", ask.Code, ask.Body)
			}
			if boundary == "role" {
				if err := rig.st.DB().Model(&store.User{}).Where("username = ?", "admin").Update("role", "user").Error; err != nil {
					t.Fatal(err)
				}
			} else if boundary == "membership" {
				admin, ok := rig.st.VerifyUser("admin", "aiseed-test-password-2026")
				if !ok {
					t.Fatal("no admin")
				}
				var membership store.TenantMembership
				if err := rig.st.DB().Where("tenant_id = ? AND user_id = ?", 1, admin.ID).First(&membership).Error; err != nil {
					t.Fatal(err)
				}
				if err := rig.st.DB().Model(&store.TenantMembership{}).Where("id = ?", membership.ID).Update("version", membership.Version+1).Error; err != nil {
					t.Fatal(err)
				}
			} else {
				if rec := rig.do(rig.session, "POST", "/api/v1/auth/logout", ""); rec.Code != 200 {
					t.Fatalf("logout %d", rec.Code)
				}
			}
			rec := rig.do(rig.session, "POST", "/api/v1/ai/changes/"+out.Changes[0].ID+"/decision", `{"decision":"confirm"}`)
			if boundary == "role" && (rec.Code != 200 || !strings.Contains(rec.Body.String(), `"http_status":403`)) {
				t.Fatalf("role %d %s", rec.Code, rec.Body)
			}
			if boundary == "session" && rec.Code != 401 {
				t.Fatalf("expired %d %s", rec.Code, rec.Body)
			}
			if boundary == "membership" && rec.Code != http.StatusForbidden {
				t.Fatalf("stale membership %d %s", rec.Code, rec.Body)
			}
			var count int64
			if err := rig.st.DB().Model(&store.PriorityClass{}).Where("name = ?", "must-not-create").Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("unauthorized mutation count=%d %v", count, err)
			}
		})
	}
}
func TestAIChangesPermissionModeWireAndOmittedDefault(t *testing.T) {
	ai := &changeAI{fakeAI: &fakeAI{available: true}, actions: []aihelper.ChangeAction{{Method: "POST", Path: "/api/v1/priority-classes", Reason: "create", Body: json.RawMessage(`{"name":"must-not-create","value":5}`)}}}
	rig := newTokenRig(t, func(d *Deps) { d.AI = ai })
	defer rig.st.Close()
	if rec := rig.do(rig.session, "POST", "/api/v1/ai/ask", `{"task":"ask","question":"create","permission_mode":"root"}`); rec.Code != 400 || !strings.Contains(rec.Body.String(), `"code":"AI_CHANGE_MODE_INVALID"`) {
		t.Fatalf("unknown mode %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(rig.session, "POST", "/api/v1/ai/ask", `{"task":"ask","question":"create"}`); rec.Code != 502 {
		t.Fatalf("omitted mode permitted modification %d %s", rec.Code, rec.Body)
	}
}

func TestPlatformTokenEnrollmentAndListCredentialBoundaries(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	for _, path := range []string{"kube", "slurm"} {
		body := kubeCreateBody
		if path == "slurm" {
			body = slurmCreateBody
		}
		if rec := rig.do(rig.session, "POST", "/api/v1/"+path+"/clusters", body); rec.Code != 201 {
			t.Fatalf("create %s: %d", path, rec.Code)
		}
	}
	for _, scope := range []string{"read", "reversible_write", "all_write"} {
		token := rig.mint(scope)
		for _, method := range []string{"POST", "DELETE"} {
			if rec := rig.do(token, method, "/api/v1/node-enrollment", `{}`); rec.Code != 403 {
				t.Errorf("%s %s credential operation: %d", scope, method, rec.Code)
			}
		}
		for _, kind := range []string{"kube", "slurm"} {
			rec := rig.do(token, "GET", "/api/v1/"+kind+"/clusters", "")
			if rec.Code != 200 || strings.Contains(rec.Body.String(), "token=") || strings.Contains(rec.Body.String(), "--token ") {
				t.Errorf("%s %s credential list: %d %s", scope, kind, rec.Code, rec.Body)
			}
		}
	}
}

func TestRetentionRequiresIrreversiblePermissionAndConfirmation(t *testing.T) {
	f := &fakeAnalytics{}
	ai := &changeAI{fakeAI: &fakeAI{available: true}, actions: []aihelper.ChangeAction{{Method: "PUT", Path: "/api/v1/data-retention", Reason: "requested retention change", Body: json.RawMessage(retentionBody)}}}
	rig := newTokenRig(t, func(d *Deps) { d.Analytics = f; d.AI = ai })
	defer rig.st.Close()
	if got := aihelper.Classify("PUT", "/api/v1/data-retention"); got != aihelper.Irreversible {
		t.Errorf("retention impact %s", got)
	}
	rec := rig.do(rig.mint(store.PlatformTokenReversibleWrite), "PUT", "/api/v1/data-retention", retentionBody)
	if rec.Code != 403 || len(f.set) != 0 {
		t.Fatalf("reversible token status=%d executions=%d", rec.Code, len(f.set))
	}
	for _, mode := range []string{"auto_reversible", "confirm"} {
		rec = rig.do(rig.session, "POST", "/api/v1/ai/ask", `{"task":"ask","question":"reduce retention","permission_mode":"`+mode+`"}`)
		var out struct {
			Changes []dto.AIChangeCard `json:"changes"`
		}
		if json.Unmarshal(rec.Body.Bytes(), &out) != nil || rec.Code != 200 || len(out.Changes) != 1 || out.Changes[0].Status != "pending" || len(f.set) != 0 {
			t.Fatalf("%s executed without confirmation: %d %s calls=%d", mode, rec.Code, rec.Body, len(f.set))
		}
		rec = rig.do(rig.session, "POST", "/api/v1/ai/changes/"+out.Changes[0].ID+"/decision", `{"decision":"confirm"}`)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"status":"done"`) || len(f.set) != 1 {
			t.Fatalf("admin confirm %d %s calls=%d", rec.Code, rec.Body, len(f.set))
		}
		f.set = nil
	}
}
