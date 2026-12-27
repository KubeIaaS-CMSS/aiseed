package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestAgentUpgradeBatchCapabilitiesBindTargetsAndRequireDurableAudit(t *testing.T) {
	r, _ := newAgentUpgradeAPIRig(t)
	preview, body := previewUpgradeRequest(t, r)
	const createPath = "/api/v1/agent-upgrades"
	call := func(token, proof, path, body string, status int) string {
		t.Helper()
		res := platformTestRequest(r.router, token, proof, http.MethodPost, path, body, "not the signed reason")
		if res.Code != status {
			t.Fatalf("%s: got %d want %d: %s", path, res.Code, status, res.Body)
		}
		return res.Body.String()
	}
	proofFor := func(fields map[string]any) string {
		t.Helper()
		fields["reason"] = testBatchUpgradeReason
		return issueTestPlatformCapability(t, r.router, r.admin, fields)
	}
	create := proofFor(map[string]any{"action": auth.PlatformAgentUpgradeCreate, "target_upgrade_snapshot": preview.CapabilitySnapshot})
	call(r.admin, "", createPath, body, http.StatusForbidden)
	call(r.admin, create, createPath, strings.Replace(body, "upgrade-b", "different-node", 1), http.StatusForbidden)
	call(r.admin, create, createPath, strings.TrimSuffix(body, "}")+`,"source_run_id":7}`, http.StatusForbidden)
	call(r.admin, create, createPath+"/1/stop", "", http.StatusForbidden)
	_, secondSession := roleTestToken(t, r.store, "admin")
	call(secondSession, create, createPath, body, http.StatusForbidden)

	db := r.store.DB()
	if err := db.Exec(`CREATE TRIGGER reject_upgrade_attempt BEFORE INSERT ON audit_events
		WHEN NEW.action = 'platform.agent_upgrade.create' BEGIN SELECT RAISE(ABORT, 'test audit write failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	call(r.admin, create, createPath, body, http.StatusServiceUnavailable)
	if runs, err := r.store.AgentUpgradeRuns(); err != nil || len(runs) != 0 {
		t.Fatalf("denied create mutated the store: %d runs, %v", len(runs), err)
	}
	if err := db.Exec("DROP TRIGGER reject_upgrade_attempt").Error; err != nil {
		t.Fatal(err)
	}
	var run dto.AgentUpgradeRun
	if err := json.Unmarshal([]byte(call(r.admin, create, createPath, body, http.StatusAccepted)), &run); err != nil || run.ID == 0 {
		t.Fatalf("invalid created run %+v: %v", run, err)
	}
	stop := proofFor(map[string]any{"action": auth.PlatformAgentUpgradeStop, "target_upgrade_run_id": run.ID})
	stopPath := fmt.Sprintf("%s/%d/stop", createPath, run.ID)
	call(r.admin, stop, fmt.Sprintf("%s/%d/stop", createPath, run.ID+1), "", http.StatusForbidden)
	const note = `{"note":"checked process state"}`
	release := proofFor(map[string]any{"action": auth.PlatformAgentUpgradeRelease, "target_upgrade_run_id": run.ID, "target_node_uuid": "upgrade-a"})
	releasePath := fmt.Sprintf("%s/%d/items/upgrade-a/release", createPath, run.ID)
	call(r.admin, stop, releasePath, note, http.StatusForbidden)
	call(r.admin, release, strings.Replace(releasePath, "upgrade-a", "upgrade-b", 1), note, http.StatusForbidden)
	call(r.admin, release, fmt.Sprintf("%s/%d/items/upgrade-a/release", createPath, run.ID+1), note, http.StatusForbidden)
	// The proof authorizes a particular item, while the service still refuses
	// a queued item that has no unknown result to release.
	call(r.admin, release, releasePath, note, http.StatusBadRequest)
	call(r.admin, stop, stopPath, "", http.StatusAccepted)

	var events []store.AuditEvent
	if err := db.Where("resource_type = ? AND correlation_id = ?", "agent_upgrade", "platform-operation-test").Order("id").Find(&events).Error; err != nil {
		t.Fatal(err)
	}
	wantActions := []string{"create", "create.result", "release", "release.result", "stop", "stop.result"}
	wantResults := []string{"REQUESTED", "OK", "REQUESTED", "REJECTED", "REQUESTED", "OK"}
	if len(events) != len(wantActions) {
		t.Fatalf("unexpected audit events: %+v", events)
	}
	for i, event := range events {
		if event.Action != "platform.agent_upgrade."+wantActions[i] || event.ResultCode != wantResults[i] ||
			event.ActorUserID == 0 || event.TenantID != 0 || event.PrincipalKind != "platform_capability" || event.Reason != testBatchUpgradeReason {
			t.Fatalf("invalid audit event: %+v", event)
		}
	}
}
