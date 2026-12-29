package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestPlatformNodeTokenRegenerationRequiresTargetProofAndDurableAudit(t *testing.T) {
	rig := newPullRig(t)
	node := rig.node("rotate-node", false, nil)
	other := rig.node("other-node", false, nil)
	const reason = "renew the node credential after maintenance"
	proof := platformTestNodeCapability(t, rig.router, rig.admin, auth.PlatformNodeTokenRegenerate, node.UUID, reason)
	path := "/api/v1/nodes/" + node.UUID + "/token/regenerate"
	for _, tc := range []struct{ session, proof, path string }{
		{rig.admin, "", path},
		{rig.member, proof, path},
		{rig.admin, proof, "/api/v1/nodes/" + other.UUID + "/token/regenerate"},
	} {
		if res := platformTestRequest(rig.router, tc.session, tc.proof, http.MethodPost, tc.path, "", reason); res.Code != http.StatusForbidden {
			t.Fatalf("unscoped token regeneration returned %d", res.Code)
		}
	}
	if err := rig.st.DB().Exec(`CREATE TRIGGER deny_node_token_regeneration_audit BEFORE INSERT ON audit_events
		WHEN NEW.action = 'platform.node.token.regenerate' BEGIN SELECT RAISE(ABORT, 'test audit write failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	res := platformTestRequest(rig.router, rig.admin, proof, http.MethodPost, path, "", reason)
	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("token regeneration without durable audit returned %d", res.Code)
	}
	if _, err := rig.st.NodeByTokenHash(node.TokenHash); err != nil {
		t.Fatalf("denied rotation invalidated the prior credential: %v", err)
	}
	if err := rig.st.DB().Exec(`DROP TRIGGER deny_node_token_regeneration_audit`).Error; err != nil {
		t.Fatal(err)
	}
	res = platformTestRequest(rig.router, rig.admin, proof, http.MethodPost, path, "", reason)
	var body struct {
		Token string `json:"token"`
	}
	if res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(res.Body.Bytes(), &body) != nil || body.Token == "" {
		t.Fatalf("authorized regeneration response: status=%d, cache=%q, has token=%t", res.Code, res.Header().Get("Cache-Control"), body.Token != "")
	}
	if _, err := rig.st.NodeByTokenHash(node.TokenHash); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old credential lookup error=%v, want not found", err)
	}
	if got, err := rig.st.NodeByTokenHash(store.HashToken(body.Token)); err != nil || got.UUID != node.UUID {
		t.Fatal("new credential was not scoped to the selected node")
	}
	var audit []store.AuditEvent
	if err := rig.st.DB().Where("resource_id = ? AND correlation_id = ?", node.UUID, "platform-operation-test").Order("id").Find(&audit).Error; err != nil {
		t.Fatal(err)
	}
	if len(audit) != 2 || audit[0].Action != "platform.node.token.regenerate" || audit[0].ResultCode != "REQUESTED" || audit[1].Action != "platform.node.token.regenerate.result" || audit[1].ResultCode != "OK" {
		t.Fatal("rotation request and result were not both audited")
	}
	encoded, err := json.Marshal(audit)
	if err != nil || strings.Contains(string(encoded), body.Token) || strings.Contains(string(encoded), proof) {
		t.Fatal("rotation audit could not be read safely")
	}
}

func TestNodeInstallCommandRequiresScopedCapabilityAndAuditsBeforeDisclosure(t *testing.T) {
	rig := newPullRig(t)
	node := rig.node("manual-install-node", false, nil)
	if err := rig.st.SetNodeServerURL(node.UUID, "https://node.example"); err != nil {
		t.Fatal(err)
	}
	other := rig.node("other-install-node", false, nil)
	const reason = "provide a controlled reinstall command"
	proof := platformTestNodeCapability(t, rig.router, rig.admin, auth.PlatformNodeCredentialsRead, node.UUID, reason)
	path := "/api/v1/nodes/" + node.UUID + "/install-command"
	for _, tc := range []struct{ session, capability, path string }{
		{rig.admin, "", path},
		{rig.member, proof, path},
		{rig.admin, proof, "/api/v1/nodes/" + other.UUID + "/install-command"},
	} {
		if res := platformTestRequest(rig.router, tc.session, tc.capability, http.MethodGet, tc.path, "", reason); res.Code != http.StatusForbidden {
			t.Fatalf("unscoped install command read returned %d", res.Code)
		}
	}
	res := platformTestRequest(rig.router, rig.admin, proof, http.MethodGet, path, "", reason)
	if res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "no-store" || !strings.Contains(res.Body.String(), node.Token) {
		t.Fatalf("authorized install command response: status=%d cache=%q token-present=%t", res.Code, res.Header().Get("Cache-Control"), strings.Contains(res.Body.String(), node.Token))
	}
	var audit []store.AuditEvent
	if err := rig.st.DB().Where("resource_id = ? AND correlation_id = ?", node.UUID, "platform-operation-test").Order("id").Find(&audit).Error; err != nil {
		t.Fatal(err)
	}
	if len(audit) != 2 || audit[0].Action != "platform.node.credentials.read" || audit[0].ResultCode != "REQUESTED" || audit[1].Action != "platform.node.credentials.read.result" || audit[1].ResultCode != "OK" {
		t.Fatal("credential disclosure was not bracketed by platform audit")
	}
	for _, event := range audit {
		if event.Reason != reason || strings.Contains(event.ResourceID, node.Token) {
			t.Fatal("credential audit contains unexpected data")
		}
	}
}

func TestNodeSSHReadRequiresScopedCapabilityAndAuditsBeforeDisclosure(t *testing.T) {
	rig := newPullRig(t)
	node := rig.node("ssh-read-node", false, nil)
	if _, err := rig.st.SetNodeSSHCredential(node.UUID, "node.example", 2222, "ubuntu", store.NodeSSHSecrets{Password: "secret-password"}); err != nil {
		t.Fatal(err)
	}
	const reason = "inspect the node recovery endpoint"
	proof := platformTestNodeCapability(t, rig.router, rig.admin, auth.PlatformNodeCredentialsRead, node.UUID, reason)
	path := "/api/v1/nodes/" + node.UUID + "/ssh"
	for _, tc := range []struct{ session, capability, path string }{
		{rig.admin, "", path},
		{rig.member, proof, path},
		{rig.admin, proof, "/api/v1/nodes/other-node/ssh"},
	} {
		if res := platformTestRequest(rig.router, tc.session, tc.capability, http.MethodGet, tc.path, "", reason); res.Code != http.StatusForbidden {
			t.Fatalf("unscoped SSH read returned %d %s", res.Code, res.Body)
		}
	}
	res := platformTestRequest(rig.router, rig.admin, proof, http.MethodGet, path, "", reason)
	if res.Code != http.StatusOK || strings.Contains(res.Body.String(), "secret-password") || !strings.Contains(res.Body.String(), `"host":"node.example"`) {
		t.Fatalf("authorized SSH read status=%d body=%s", res.Code, res.Body)
	}
	var audit []store.AuditEvent
	if err := rig.st.DB().Where("resource_id = ? AND correlation_id = ?", node.UUID, "platform-operation-test").Order("id").Find(&audit).Error; err != nil {
		t.Fatal(err)
	}
	if len(audit) != 2 || audit[0].Action != "platform.node.credentials.read" || audit[0].ResultCode != "REQUESTED" || audit[1].Action != "platform.node.credentials.read.result" || audit[1].ResultCode != "OK" {
		t.Fatalf("SSH read audit = %+v", audit)
	}
}

func TestNodeDeleteRequiresScopedCapabilityAndAuditsBeforeMutation(t *testing.T) {
	rig := newPullRig(t)
	node := rig.node("delete-capability-node", false, nil)
	const reason = "retire the node after maintenance"
	proof := platformTestNodeCapability(t, rig.router, rig.admin, auth.PlatformNodeDelete, node.UUID, reason)
	path := "/api/v1/nodes/" + node.UUID + "?force=true"
	if res := platformTestRequest(rig.router, rig.admin, "", http.MethodDelete, path, "", reason); res.Code != http.StatusForbidden {
		t.Fatalf("unscoped node delete returned %d %s", res.Code, res.Body)
	}
	if res := platformTestRequest(rig.router, rig.member, proof, http.MethodDelete, path, "", reason); res.Code != http.StatusForbidden {
		t.Fatalf("member node delete returned %d %s", res.Code, res.Body)
	}
	res := platformTestRequest(rig.router, rig.admin, proof, http.MethodDelete, path, "", reason)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"status":"deleted"`) {
		t.Fatalf("authorized node delete status=%d body=%s", res.Code, res.Body)
	}
	var audit []store.AuditEvent
	if err := rig.st.DB().Where("resource_id = ? AND correlation_id = ?", node.UUID, "platform-operation-test").Order("id").Find(&audit).Error; err != nil {
		t.Fatal(err)
	}
	if len(audit) != 2 || audit[0].Action != "platform.node.delete" || audit[0].ResultCode != "REQUESTED" || audit[1].Action != "platform.node.delete.result" || audit[1].ResultCode != "OK" {
		t.Fatalf("node delete audit = %+v", audit)
	}
}

func TestNodeRenameRequiresScopedCapabilityAndAuditsBeforeMutation(t *testing.T) {
	rig := newPullRig(t)
	node := rig.node("rename-capability-node", false, nil)
	const reason = "normalize the platform node display name"
	proof := platformTestNodeCapability(t, rig.router, rig.admin, auth.PlatformNodeNameWrite, node.UUID, reason)
	path := "/api/v1/nodes/" + node.UUID + "/name"
	for _, tc := range []struct{ session, capability, path string }{
		{rig.admin, "", path},
		{rig.member, proof, path},
		{rig.admin, proof, "/api/v1/nodes/other-node/name"},
	} {
		if res := platformTestRequest(rig.router, tc.session, tc.capability, http.MethodPatch, tc.path, `{"name":"renamed"}`, reason); res.Code != http.StatusForbidden {
			t.Fatalf("unscoped node rename returned %d %s", res.Code, res.Body)
		}
	}
	res := platformTestRequest(rig.router, rig.admin, proof, http.MethodPatch, path, `{"name":"renamed"}`, reason)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"name":"renamed"`) {
		t.Fatalf("authorized node rename status=%d body=%s", res.Code, res.Body)
	}
	var audit []store.AuditEvent
	if err := rig.st.DB().Where("resource_id = ? AND correlation_id = ?", node.UUID, "platform-operation-test").Order("id").Find(&audit).Error; err != nil {
		t.Fatal(err)
	}
	if len(audit) != 2 || audit[0].Action != "platform.node.name.write" || audit[0].ResultCode != "REQUESTED" || audit[1].Action != "platform.node.name.write.result" || audit[1].ResultCode != "OK" {
		t.Fatalf("node rename audit = %+v", audit)
	}
}

func TestPlatformNodeOperationsRequireScopedProofAndAuditBeforeRestart(t *testing.T) {
	rig := newPullRig(t)
	node := rig.runtimeNode("audited-restart", "docker", true)
	other := rig.runtimeNode("different-node", "docker", true)
	rig.runtime.afterRestart[node.UUID] = &proto.RuntimeProxyStatus{Systemd: true}
	const reason = "apply configuration during the maintenance window"
	proof := platformTestNodeCapability(t, rig.router, rig.admin, auth.PlatformNodeRuntimeRestart, node.UUID, reason)
	path := "/api/v1/nodes/" + node.UUID
	for _, tc := range []struct{ proof, method, url string }{
		{"", http.MethodPost, path + "/runtime/restart"},
		{"", http.MethodPost, path + "/upgrade"},
		{"", http.MethodPost, path + "/evict"},
		{"", http.MethodPut, path + "/ssh"},
		{"", http.MethodDelete, path + "/ssh"},
		{"", http.MethodPost, path + "/recovery/probe"},
		{proof, http.MethodPost, "/api/v1/nodes/" + other.UUID + "/runtime/restart"},
		{proof, http.MethodPost, path + "/upgrade"},
		{proof, http.MethodPost, path + "/recovery/probe"},
	} {
		if res := platformTestRequest(rig.router, rig.admin, tc.proof, tc.method, tc.url, "", "other reason"); res.Code != http.StatusForbidden {
			t.Fatalf("%s %s = %d %s", tc.method, tc.url, res.Code, res.Body)
		}
	}
	path += "/runtime/restart"
	const trigger = "reject_platform_node_attempt"
	if err := rig.st.DB().Exec(`CREATE TRIGGER ` + trigger + ` BEFORE INSERT ON audit_events
		WHEN NEW.action = 'platform.node.runtime.restart' BEGIN SELECT RAISE(ABORT, 'test audit write failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if res := platformTestRequest(rig.router, rig.admin, proof, http.MethodPost, path, "", reason); res.Code != http.StatusServiceUnavailable {
		t.Fatalf("restart without durable audit = %d %s", res.Code, res.Body)
	}
	if len(rig.runtime.restarts) != 0 {
		t.Fatalf("refused restart contacted the agent: %v", rig.runtime.restarts)
	}
	if err := rig.st.DB().Exec("DROP TRIGGER " + trigger).Error; err != nil {
		t.Fatal(err)
	}
	if res := platformTestRequest(rig.router, rig.admin, proof, http.MethodPost, path, "", "unsigned reason"); res.Code != http.StatusOK {
		t.Fatalf("authorized restart = %d %s", res.Code, res.Body)
	}
	var audit []store.AuditEvent
	if err := rig.st.DB().Where("resource_id = ? AND correlation_id = ?", node.UUID, "platform-operation-test").Order("id").Find(&audit).Error; err != nil {
		t.Fatal(err)
	}
	if len(audit) != 2 || audit[0].Action != "platform.node.runtime.restart" || audit[0].ResultCode != "REQUESTED" ||
		audit[1].Action != "platform.node.runtime.restart.result" || audit[1].ResultCode != "OK" {
		t.Fatalf("restart audit = %+v", audit)
	}
	for _, event := range audit {
		if event.TenantID != 0 || event.ActorUserID == 0 || event.PrincipalKind != "platform_capability" || event.Reason != reason {
			t.Fatalf("invalid platform audit scope: %+v", event)
		}
	}
}
