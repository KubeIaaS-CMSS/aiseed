package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestTenantGrantCannotExpandPlatformScope(t *testing.T) {
	for _, kind := range []string{"ungranted", "read_to_use", "use_to_manage", "manage_to_terminal", "expired", "future", "revoked", "narrow"} {
		t.Run(kind, func(t *testing.T) {
			rig := newTenantRouteRoleRig(t)
			token := rig.token(t, auth.TenantRoleAdmin)
			node, err := rig.st.RegisterNode("untrusted-admin-node", "hash", "private platform node")
			if err != nil {
				t.Fatal(err)
			}
			actions, requested := []string{store.GrantActionUse}, "manage"
			if kind == "read_to_use" {
				actions, requested = []string{store.GrantActionRead}, "use"
			}
			if kind == "manage_to_terminal" {
				actions, requested = []string{store.GrantActionManage}, "terminal"
			}
			if kind == "narrow" {
				actions, requested = []string{store.GrantActionUse, store.GrantActionTerminal}, "read"
			}
			if kind != "ungranted" {
				var until *time.Time
				if kind == "expired" {
					past := time.Now().Add(-time.Hour)
					until = &past
				}
				from := time.Now().Add(-2 * time.Hour)
				if kind == "future" {
					from = time.Now().Add(time.Hour)
				}
				if _, err := rig.st.GrantTenantResource(1, node.ID, 0, store.ResourceTypeNode, actions, from, until); err != nil {
					t.Fatal(err)
				}
				if kind == "revoked" {
					if err := rig.st.RevokeTenantResource(1, node.ID, store.ResourceTypeNode); err != nil {
						t.Fatal(err)
					}
				}
			}
			var before []store.TenantResourceGrant
			if err := rig.st.DB().Order("id").Find(&before).Error; err != nil {
				t.Fatal(err)
			}
			body := fmt.Sprintf(`{"resource_type":"node","resource_id":%d,"actions":[%q]}`, node.ID, requested)
			status := rig.do(t, token, http.MethodPut, "/api/v1/tenant/grants", body)
			if kind == "narrow" {
				if status != http.StatusOK {
					t.Fatalf("narrowing status=%d", status)
				}
				rows, err := rig.st.ListTenantResourceGrants(1, "node")
				var previousVersion uint64
				for _, row := range before {
					if row.ResourceType == store.ResourceTypeNode && row.ResourceID == node.ID {
						previousVersion = row.Version
					}
				}
				if err != nil || len(rows) != 1 || rows[0].Actions != (store.ResourceGrantActions{Read: true}) || previousVersion == 0 || rows[0].Version != previousVersion+1 {
					t.Fatalf("narrowed grant=%+v err=%v", rows, err)
				}
				return
			}
			if status != http.StatusForbidden && status != http.StatusNotFound {
				t.Errorf("scope expanded status=%d", status)
			}
			var after []store.TenantResourceGrant
			if err := rig.st.DB().Order("id").Find(&after).Error; err != nil {
				t.Fatal(err)
			}
			a, _ := json.Marshal(before)
			b, _ := json.Marshal(after)
			if string(a) != string(b) {
				t.Fatalf("rejected request changed grant: before=%s after=%s", a, b)
			}
		})
	}
}

func TestPlatformGrantRejectsTenantRolesAndUnauthenticatedRequests(t *testing.T) {
	rig := newTenantRouteRoleRig(t)
	for _, role := range []string{auth.TenantRoleViewer, auth.TenantRoleOperator, auth.TenantRoleAdmin} {
		if status := rig.do(t, rig.token(t, role), http.MethodPut, "/api/v1/platform/tenants/1/grants?reason=test", `{"resource_type":"node","resource_id":1,"actions":["manage"]}`); status != http.StatusForbidden {
			t.Fatalf("tenant role %s platform grant status=%d", role, status)
		}
	}
	if status := rig.do(t, "", http.MethodPut, "/api/v1/platform/tenants/1/grants", "{}"); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated platform grant status=%d", status)
	}
	if status := rig.do(t, rig.token(t, auth.TenantRoleAdmin), http.MethodPost, "/api/v1/platform/tenants/1/grants", "{}"); status != http.StatusMethodNotAllowed {
		t.Fatalf("unsupported platform grant method status=%d", status)
	}
}

func TestNodeEnrollmentDoesNotGrantActiveTenantAccess(t *testing.T) {
	for _, install := range []bool{false, true} {
		t.Run(fmt.Sprintf("install_%v", install), func(t *testing.T) {
			rig := newTokenRig(t, func(d *Deps) { d.NodeInstaller = &fakeInstaller{} })
			t.Cleanup(func() { _ = rig.st.Close() })
			enableTestCredentialEncryption(t, rig.st)
			path, body, want := "/api/v1/nodes", `{"name":"unassigned node","server_url":"http://server.example"}`, http.StatusCreated
			if install {
				path, body, want = "/api/v1/nodes/install", `{"target":"root@example.com","password":"fixture","server_url":"http://server.example","name":"unassigned node"}`, http.StatusOK
			}
			var res *httptest.ResponseRecorder
			if install {
				const reason = "install node for grant boundary test"
				proof := platformTestCapability(t, rig.h, rig.session, auth.PlatformNodeProvisionWrite, 0, reason)
				res = platformTestRequest(rig.h, rig.session, proof, http.MethodPost, path, body, reason)
			} else {
				const reason = "register node for grant boundary test"
				proof := platformTestCapability(t, rig.h, rig.session, auth.PlatformNodeCreate, 0, reason)
				res = platformTestRequest(rig.h, rig.session, proof, http.MethodPost, path, body, reason)
			}
			if res.Code != want {
				t.Fatalf("enrollment status=%d body=%s", res.Code, res.Body)
			}
			var nodes []store.Node
			if err := rig.st.DB().Where("name = ?", "unassigned node").Find(&nodes).Error; err != nil || len(nodes) != 1 {
				t.Fatalf("nodes=%+v err=%v", nodes, err)
			}
			var count int64
			if err := rig.st.DB().Model(&store.TenantResourceGrant{}).Where("resource_type = ? AND resource_id = ?", store.ResourceTypeNode, nodes[0].ID).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("enrollment implicitly authorized active tenant: grants=%d err=%v", count, err)
			}
			for _, action := range []string{store.GrantActionRead, store.GrantActionUse, store.GrantActionManage, store.GrantActionTerminal} {
				if _, err := rig.st.NodeWithGPUsForTenant(nodes[0].UUID, 1, action); err != store.ErrNotFound {
					t.Fatalf("unassigned node action=%s err=%v", action, err)
				}
			}
		})
	}
}

func TestPlatformGrantRequiresExplicitTargetReasonAndAudit(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	other, err := rig.st.CreateTenant("grant-recipient", "Recipient", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	node, err := rig.st.RegisterNode("platform-grant-target", "hash", "Grant target")
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/platform/tenants/%d/grants", other.ID)
	body := fmt.Sprintf(`{"resource_type":"node","resource_id":%d,"actions":["read","use"]}`, node.ID)
	if rec := rig.do(rig.session, http.MethodPut, path, body); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing reason status=%d body=%s", rec.Code, rec.Body)
	}
	capability := platformTestCapability(t, rig.h, rig.session, auth.PlatformTenantGrants, other.ID, "approved capacity")
	rec := platformTestRequest(rig.h, rig.session, capability, http.MethodPut, path, body, "approved capacity")
	if rec.Code != http.StatusOK {
		t.Fatalf("explicit grant status=%d body=%s", rec.Code, rec.Body)
	}
	var wire struct {
		TenantID   uint                       `json:"tenant_id"`
		ResourceID uint                       `json:"resource_id"`
		Actions    store.ResourceGrantActions `json:"actions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &wire); err != nil || wire.TenantID != other.ID || wire.ResourceID != node.ID || wire.Actions != (store.ResourceGrantActions{Read: true, Use: true}) {
		t.Fatalf("grant wire=%s err=%v", rec.Body, err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &fields); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	wantKeys := []string{"actions", "allowed_actions", "created_at", "created_by", "id", "resource_id", "resource_type", "status", "tenant_id", "updated_at", "valid_from", "version"}
	if !reflect.DeepEqual(keys, wantKeys) || string(fields["actions"]) != `{"read":true,"use":true,"manage":false,"terminal":false}` || string(fields["status"]) != `"active"` || string(fields["version"]) != "1" {
		t.Fatalf("unexpected grant wire fields=%v body=%s", keys, rec.Body)
	}
	var events []store.AuditEvent
	if err := rig.st.DB().Where("action = ?", "platform.grant.upsert").Find(&events).Error; err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].TargetTenantID == nil || *events[0].TargetTenantID != other.ID || events[0].Reason != "approved capacity" || events[0].CorrelationID == "" {
		t.Fatalf("platform audit=%+v", events)
	}
	for _, invalid := range []string{strings.Replace(body, "node", "unregistered_type", 1), strings.Replace(body, fmt.Sprint(node.ID), "999999", 1)} {
		if got := platformTestRequest(rig.h, rig.session, capability, http.MethodPut, path, invalid, "approved capacity"); got.Code != http.StatusBadRequest && got.Code != http.StatusNotFound {
			t.Fatalf("invalid grant accepted=%d %s", got.Code, got.Body)
		}
	}
}
