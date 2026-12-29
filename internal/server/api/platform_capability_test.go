package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func platformTestCapability(t *testing.T, h http.Handler, session, action string, target uint, reason string) string {
	t.Helper()
	return issueTestPlatformCapability(t, h, session, map[string]any{"action": action, "target_tenant_id": target, "reason": reason})
}

func platformTestNodeCapability(t *testing.T, h http.Handler, session, action, uuid, reason string) string {
	t.Helper()
	return issueTestPlatformCapability(t, h, session, map[string]any{"action": action, "target_node_uuid": uuid, "reason": reason})
}

func issueTestPlatformCapability(t *testing.T, h http.Handler, session string, payload map[string]any) string {
	t.Helper()
	rec := platformTestCapabilityResponse(t, h, session, payload)
	if rec.Code != http.StatusCreated {
		t.Fatalf("capability issue=%d %s", rec.Code, rec.Body)
	}
	return decodeTestPlatformCapability(t, rec)
}

func platformTestCapabilityResponse(t *testing.T, h http.Handler, session string, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/platform/capabilities", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+session)
	req.Header.Set("X-Correlation-ID", "platform-capability-test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeTestPlatformCapability(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var out struct {
		Capability string `json:"capability"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Capability == "" {
		t.Fatalf("capability response=%s err=%v", rec.Body, err)
	}
	return out.Capability
}

func platformTestNodeOperation(t *testing.T, h http.Handler, session, action, uuid, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	const reason = "verify authorized node operation"
	rec := platformTestCapabilityResponse(t, h, session, map[string]any{"action": action, "target_node_uuid": uuid, "reason": reason})
	if rec.Code == http.StatusNotFound {
		return rec
	}
	if rec.Code != http.StatusCreated {
		t.Fatalf("capability issue=%d %s", rec.Code, rec.Body)
	}
	return platformTestRequest(h, session, decodeTestPlatformCapability(t, rec), method, path, body, reason)
}

func platformTestRequest(h http.Handler, session, capability, method, path, body, reason string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+session)
	req.Header.Set("X-Aiseed-Platform-Capability", capability)
	req.Header.Set("X-Aiseed-Access-Reason", reason)
	req.Header.Set("X-Correlation-ID", "platform-operation-test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPlatformGrantNeedsSessionBoundCapability(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	other, err := rig.st.CreateTenant("cap-recipient", "Recipient", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	node, err := rig.st.RegisterNode("cap-node", "hash", "Node")
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/platform/tenants/%d/grants", other.ID)
	body := fmt.Sprintf(`{"resource_type":"node","resource_id":%d,"actions":["use"]}`, node.ID)
	if res := platformTestRequest(rig.h, rig.session, "", http.MethodPut, path, body, "allocate"); res.Code != http.StatusForbidden {
		t.Fatalf("plain admin session grant=%d %s", res.Code, res.Body)
	}
	capability := platformTestCapability(t, rig.h, rig.session, "tenant.grants.write", other.ID, "allocate")
	for _, tc := range []struct{ name, proof, path, reason string }{
		{"tampered", capability + "x", path, "allocate"},
		{"other_target", capability, "/api/v1/platform/tenants/1/grants", "allocate"},
		{"other_reason", capability, path, "different reason"},
		{"other_action", capability, "/api/v1/platform/tenants", "allocate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			method := http.MethodPut
			if tc.name == "other_action" {
				method = http.MethodGet
			}
			if res := platformTestRequest(rig.h, rig.session, tc.proof, method, tc.path, body, tc.reason); res.Code != http.StatusForbidden {
				t.Fatalf("scope bypass=%d %s", res.Code, res.Body)
			}
		})
	}
	var grants int64
	if err := rig.st.DB().Model(&store.TenantResourceGrant{}).Where("resource_type = ?", store.ResourceTypeNode).Count(&grants).Error; err != nil || grants != 0 {
		t.Fatalf("denied calls changed grants=%d err=%v", grants, err)
	}
	if res := platformTestRequest(rig.h, rig.session, capability, http.MethodPut, path, body, "allocate"); res.Code != http.StatusOK {
		t.Fatalf("capability grant=%d %s", res.Code, res.Body)
	}
	var event store.AuditEvent
	if err := rig.st.DB().Where("action = ?", "platform.grant.upsert").First(&event).Error; err != nil || event.PrincipalKind != "platform_capability" {
		t.Fatalf("capability audit=%+v err=%v", event, err)
	}
	login := rig.do("", http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"aiseed-test-password-2026"}`)
	var second struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(login.Body.Bytes(), &second); err != nil || login.Code != http.StatusOK || second.Token == "" {
		t.Fatalf("second login=%d %s err=%v", login.Code, login.Body, err)
	}
	if res := platformTestRequest(rig.h, second.Token, capability, http.MethodPut, path, body, "allocate"); res.Code != http.StatusForbidden {
		t.Fatalf("capability reused by another session=%d %s", res.Code, res.Body)
	}
	if res := rig.do(capability, http.MethodGet, "/api/v1/models", ""); res.Code != http.StatusUnauthorized {
		t.Fatalf("capability accepted as login JWT=%d", res.Code)
	}
	if res := rig.do(rig.mint(store.PlatformTokenAllWrite), http.MethodPost, "/api/v1/platform/capabilities", `{"action":"tenant.grants.write","target_tenant_id":1,"reason":"allocate"}`); res.Code != http.StatusForbidden {
		t.Fatalf("ordinary platform token minted capability=%d %s", res.Code, res.Body)
	}
	if res := rig.do(rig.session, http.MethodPost, "/api/v1/auth/logout", ""); res.Code != http.StatusOK {
		t.Fatalf("logout=%d %s", res.Code, res.Body)
	}
	if res := platformTestRequest(rig.h, rig.session, capability, http.MethodPut, path, body, "allocate"); res.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session used capability=%d %s", res.Code, res.Body)
	}
}

func TestPlatformForceStopDeploymentRequiresTenantCapabilityAndAudits(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	tenant, err := rig.st.CreateTenant("force-stop-tenant", "Force stop tenant", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	dep, err := rig.st.CreateDeployment(&store.Deployment{
		TenantID: tenant.ID, Name: "drained-deployment", State: store.DeployActive, Replicas: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/platform/tenants/%d/deployments/%d/force-stop", tenant.ID, dep.ID)
	const reason = "revoke grant drain cleanup"
	capability := platformTestCapability(t, rig.h, rig.session, auth.PlatformDeploymentForceStop, tenant.ID, reason)
	if res := platformTestRequest(rig.h, rig.session, "", http.MethodPost, path, "", reason); res.Code != http.StatusForbidden {
		t.Fatalf("force-stop without capability = %d %s", res.Code, res.Body)
	}
	if res := platformTestRequest(rig.h, rig.session, capability, http.MethodPost, path, "", reason); res.Code != http.StatusAccepted {
		t.Fatalf("force-stop = %d %s", res.Code, res.Body)
	}
	got, err := rig.st.GetDeploymentForTenant(dep.ID, tenant.ID)
	if err != nil || got.State != store.DeployStopped {
		t.Fatalf("deployment after force-stop = %+v err=%v", got, err)
	}
	var event store.AuditEvent
	if err := rig.st.DB().Where("action = ? AND resource_id = ?", "platform.deployment.force_stop", stringID(dep.ID)).First(&event).Error; err != nil {
		t.Fatalf("force-stop audit missing: %v", err)
	}
	if event.TenantID != tenant.ID || event.Reason != reason || event.CorrelationID != "platform-operation-test" || event.PrincipalKind != "platform_capability" {
		t.Fatalf("force-stop audit = %+v", event)
	}

	other, err := rig.st.CreateTenant("force-stop-other", "Other", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	otherPath := fmt.Sprintf("/api/v1/platform/tenants/%d/deployments/%d/force-stop", other.ID, dep.ID)
	if res := platformTestRequest(rig.h, rig.session, capability, http.MethodPost, otherPath, "", reason); res.Code != http.StatusForbidden {
		t.Fatalf("capability crossed tenant target = %d %s", res.Code, res.Body)
	}
}

func TestPlatformHostTerminalDeniedAttemptIsAudited(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	node, err := rig.st.RegisterNode("host-terminal-audit", "host-terminal-audit-token", "host-terminal-audit")
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/platform/nodes/" + node.UUID + "/host-terminal"
	if res := platformTestRequest(rig.h, rig.session, "", http.MethodGet, path, "", "host terminal denied test"); res.Code != http.StatusForbidden {
		t.Fatalf("host terminal without capability = %d %s", res.Code, res.Body)
	}
	var event store.AuditEvent
	if err := rig.st.DB().Where("action = ? AND resource_id = ?", "platform.host_terminal.denied", node.UUID).First(&event).Error; err != nil {
		t.Fatalf("host terminal denial audit missing: %v", err)
	}
	if event.ResultCode != "DENIED" || event.Reason != "host terminal denied test" || event.CorrelationID != "platform-operation-test" {
		t.Fatalf("host terminal denial audit = %+v", event)
	}
}

func TestPlatformGrantNodeByPublicUUID(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	peer, err := rig.st.CreateTenant("uuid-grant-peer", "Peer", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	const createReason = "register node for public identity grant test"
	createProof := platformTestCapability(t, rig.h, rig.session, auth.PlatformNodeCreate, 0, createReason)
	created := platformTestRequest(rig.h, rig.session, createProof, http.MethodPost, "/api/v1/nodes", `{"name":"public-id-target","server_url":"http://example.invalid"}`, createReason)
	var enrolled struct {
		Node struct{ UUID string }
	}
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &enrolled) != nil || enrolled.Node.UUID == "" {
		t.Fatalf("node enrollment did not return a public UUID: %d", created.Code)
	}
	path := fmt.Sprintf("/api/v1/platform/tenants/%d/grants", peer.ID)
	const reason = "allocate node using public identity"
	capability := platformTestCapability(t, rig.h, rig.session, "tenant.grants.write", peer.ID, reason)
	uuid := enrolled.Node.UUID
	body := fmt.Sprintf(`{"resource_type":"node","resource_uuid":%q,"actions":["read","use"]}`, uuid)
	for _, failure := range []struct {
		name, proof, body string
		code              int
	}{
		{"missing capability", "", body, http.StatusForbidden},
		{"unknown UUID", capability, `{"resource_type":"node","resource_uuid":"00000000000000000000000000000000","actions":["read"]}`, http.StatusNotFound},
		{"ambiguous selectors", capability, fmt.Sprintf(`{"resource_type":"node","resource_id":0,"resource_uuid":%q,"actions":["read"]}`, uuid), http.StatusBadRequest},
		{"non-node UUID", capability, fmt.Sprintf(`{"resource_type":"storage","resource_uuid":%q,"actions":["read"]}`, uuid), http.StatusBadRequest},
	} {
		t.Run(failure.name, func(t *testing.T) {
			if res := platformTestRequest(rig.h, rig.session, failure.proof, http.MethodPut, path, failure.body, reason); res.Code != failure.code {
				t.Errorf("grant request = %d, want %d: %s", res.Code, failure.code, res.Body)
			}
		})
	}
	if grants, err := rig.st.ListTenantResourceGrants(peer.ID, store.ResourceTypeNode); err != nil || len(grants) != 0 {
		t.Fatalf("denied requests made grants: %v, %v", grants, err)
	}
	res := platformTestRequest(rig.h, rig.session, capability, http.MethodPut, path, body, reason)
	var wire tenantGrantDTO
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &wire) != nil || wire.TenantID != peer.ID || wire.ResourceType != "node" {
		t.Fatalf("UUID grant did not persist: %d %s", res.Code, res.Body)
	}
	node, err := rig.st.NodeByUUID(uuid)
	if err != nil || wire.ResourceID != node.ID {
		t.Fatalf("grant resolved a different node: %+v %v", wire, err)
	}
	var event store.AuditEvent
	if err := rig.st.DB().Where("action = ? AND tenant_id = ? AND resource_id = ?", "platform.grant.upsert", peer.ID, stringID(node.ID)).First(&event).Error; err != nil || event.Reason != reason || event.CorrelationID != "platform-operation-test" {
		t.Fatalf("UUID grant omitted platform audit identity or correlation: %+v %v", event, err)
	}
}
