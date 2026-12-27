package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestNodeRouteHidesNodeAfterTenantGrantRevocation(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	admin, err := rig.st.AuthenticateUser("admin", "aiseed-test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	node, _, err := rig.st.CreateNodePending("grant-route-node", "agent_dial")
	if err != nil {
		t.Fatal(err)
	}
	second := store.Tenant{Slug: "node-grant-route", Name: "Node Grant Route", Status: store.TenantStatusActive}
	if err := rig.st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	if err := rig.st.DB().Create(&store.TenantMembership{TenantID: second.ID, UserID: admin.ID, Role: store.TenantRoleAdmin, Status: store.MembershipStatusActive, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := rig.st.GrantTenantResource(second.ID, node.ID, admin.ID, store.ResourceTypeNode, []string{store.GrantActionRead, store.GrantActionUse, store.GrantActionManage, store.GrantActionTerminal}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	switched := rig.do(rig.session, http.MethodPost, "/api/v1/auth/tenant/switch", fmt.Sprintf(`{"tenant_id":%d}`, second.ID))
	if switched.Code != http.StatusOK {
		t.Fatalf("switch status=%d body=%s", switched.Code, switched.Body)
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(switched.Body.Bytes(), &body); err != nil || body.Token == "" {
		t.Fatalf("switch response=%s err=%v", switched.Body, err)
	}
	if rec := rig.do(body.Token, http.MethodGet, "/api/v1/nodes/"+node.UUID, ""); rec.Code != http.StatusOK {
		t.Fatalf("granted node status=%d body=%s", rec.Code, rec.Body)
	}
	if err := rig.st.RevokeTenantResource(second.ID, node.ID, store.ResourceTypeNode); err != nil {
		t.Fatal(err)
	}
	if rec := rig.do(body.Token, http.MethodGet, "/api/v1/nodes/"+node.UUID, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("revoked node status=%d body=%s", rec.Code, rec.Body)
	}
}

func TestTenantAdminCannotMutatePlatformNodeFacts(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	node, _, err := rig.st.CreateNodePending("platform-node-boundary", "agent_dial")
	if err != nil {
		t.Fatal(err)
	}
	signer, err := auth.NewTokenSigner("platform-node-boundary-secret", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	rig.h = Router(Deps{Store: rig.st, AuthSigner: signer})
	userToken, err := managementSessionTestToken(t, rig.st, signer, auth.Claims{Username: "platform-node-tenant-admin", Role: "user", TenantRole: auth.TenantRoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	user, err := rig.st.AuthenticateUser("platform-node-tenant-admin", "password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rig.st.GrantTenantResource(1, node.ID, user.ID, store.ResourceTypeNode, []string{store.GrantActionRead, store.GrantActionUse, store.GrantActionManage}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		method string
		suffix string
		body   string
	}{
		{http.MethodPatch, "runtime", `{"runtime":"docker"}`},
		{http.MethodPatch, "accelerator", `{"accelerator":"nvidia"}`},
		{http.MethodPost, "doctor", ""},
		{http.MethodPost, "upgrade", ""},
		{http.MethodPut, "labels", `{"labels":{"pool":"tenant"}}`},
		{http.MethodPut, "scheduling", `{"scheduling":"cordoned"}`},
		{http.MethodPut, "gpus/scheduling", `{"scheduling":"cordoned"}`},
		{http.MethodPost, "gpus/recheck", ""},
		{http.MethodPost, "evict", ""},
		{http.MethodPatch, "name", `{"name":"tenant-renamed"}`},
		{http.MethodDelete, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.method+"/"+tc.suffix, func(t *testing.T) {
			path := "/api/v1/nodes/" + node.UUID
			if tc.suffix != "" {
				path += "/" + tc.suffix
			}
			rec := rig.do(userToken, tc.method, path, tc.body)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), ErrorAdministratorRequired) {
				t.Fatalf("body=%s, want %s", rec.Body, ErrorAdministratorRequired)
			}
		})
	}
}
