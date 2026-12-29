package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/nodelabel"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestPlatformResumeSchedulingChecksOwnershipCleanupAndGrants(t *testing.T) {
	r := newTokenRig(t)
	t.Cleanup(func() { _ = r.st.Close() })
	tenant, err := r.st.CreateTenant("resume-tenant", "Resume tenant", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	node := func(uuid string) *store.Node {
		t.Helper()
		n, err := r.st.RegisterNode(uuid, store.HashToken(uuid), uuid)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.st.UpdateNodeStatus(uuid, proto.NodeStatus{GPUs: []proto.GPUInfo{{
			Index: 0, UUID: uuid + "-gpu", Name: "A100", Vendor: "nvidia", Healthy: true, MemoryTotalBytes: 40 << 30,
		}}}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	old, spare := node("resume-old"), node("resume-spare")
	grant := func(n *store.Node, action string) {
		t.Helper()
		if _, err := r.st.GrantTenantResource(tenant.ID, n.ID, 1, store.ResourceTypeNode, []string{action}, time.Now().UTC(), nil); err != nil {
			t.Fatal(err)
		}
	}
	grant(old, store.GrantActionUse)
	grant(spare, store.GrantActionRead)
	dep := func(name string, state store.DeploymentState) *store.Deployment {
		t.Helper()
		out, err := r.st.CreateDeployment(&store.Deployment{
			TenantID: tenant.ID, NodeID: old.ID, Name: name, ServedName: name, Engine: "vllm", State: state, Replicas: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	automatic, pinned := dep("resume-auto", store.DeployActive), dep("resume-pinned", store.DeployStopped)
	if err := r.st.SetDeploymentRequirements(pinned.ID, nodelabel.Requirements{nodelabel.KeyNode: {old.UUID}}, store.PlacementSpread); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.CreateInstance(&store.Instance{UUID: "resume-cleanup", DeploymentID: automatic.ID, NodeID: old.ID, State: proto.InstRunning, GPUIndexes: "[0]"}); err != nil {
		t.Fatal(err)
	}
	if err := r.st.RevokeTenantResource(tenant.ID, old.ID, store.ResourceTypeNode); err != nil {
		t.Fatal(err)
	}
	const reason = "restore permitted placement after drain"
	payload := func(tenantID, deploymentID uint) map[string]any {
		return map[string]any{"action": auth.PlatformDeploymentResume, "target_tenant_id": tenantID, "target_deployment_id": deploymentID, "reason": reason}
	}
	if rec := platformTestCapabilityResponse(t, r.h, r.session, payload(tenant.ID, 0)); rec.Code != http.StatusBadRequest {
		t.Fatalf("issue without deployment = %d %s", rec.Code, rec.Body)
	}
	proof := issueTestPlatformCapability(t, r.h, r.session, payload(tenant.ID, automatic.ID))
	pinProof := issueTestPlatformCapability(t, r.h, r.session, payload(tenant.ID, pinned.ID))
	wrongTenantProof := issueTestPlatformCapability(t, r.h, r.session, payload(1, automatic.ID))
	do := func(tenantID, id uint, proof string, want int, detail string) {
		t.Helper()
		path := fmt.Sprintf("/api/v1/platform/tenants/%d/deployments/%d/resume-scheduling", tenantID, id)
		rec := platformTestRequest(r.h, r.session, proof, http.MethodPost, path, "", reason)
		if rec.Code != want || !strings.Contains(rec.Body.String(), detail) || (want == 204 && rec.Body.Len() != 0) {
			t.Fatalf("resume = %d %s; want %d %q", rec.Code, rec.Body, want, detail)
		}
	}
	do(tenant.ID, automatic.ID, "", 403, "")
	do(tenant.ID, pinned.ID, proof, 403, "")
	do(1, automatic.ID, proof, 403, "")
	do(1, automatic.ID, wrongTenantProof, 404, "")
	do(tenant.ID, automatic.ID, proof, 409, "DEPLOYMENT_GRANT_CLEANUP_PENDING")
	if err := r.st.DeleteInstance("resume-cleanup"); err != nil {
		t.Fatal(err)
	}
	do(tenant.ID, automatic.ID, proof, 409, "DEPLOYMENT_GRANT_PLACEMENT_UNAVAILABLE")
	grant(spare, store.GrantActionUse)
	do(tenant.ID, pinned.ID, pinProof, 409, "DEPLOYMENT_GRANT_PLACEMENT_UNAVAILABLE")
	// Treat the entire eligible card as temporarily occupied.
	if err := r.st.DB().Model(&store.GPU{}).Where("node_id = ?", spare.ID).Update("foreign_processes", `[{"pid":123}]`).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.st.DB().Exec(`CREATE TRIGGER reject_resume_audit BEFORE INSERT ON audit_events
		WHEN NEW.action = 'platform.deployment.resume_scheduling' BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END`).Error; err != nil {
		t.Fatal(err)
	}
	assertState := func(id uint, state store.DeploymentState, blocked bool) {
		t.Helper()
		got, err := r.st.GetDeploymentForTenant(id, tenant.ID)
		if err != nil || got.State != state || got.ExpansionBlocked != blocked || (!blocked && got.ExpansionBlockReason != "") {
			t.Fatalf("state after resume = %+v %v", got, err)
		}
	}
	do(tenant.ID, automatic.ID, proof, 503, "")
	assertState(automatic.ID, store.DeployActive, true)
	if err := r.st.DB().Exec("DROP TRIGGER reject_resume_audit").Error; err != nil {
		t.Fatal(err)
	}
	do(tenant.ID, automatic.ID, proof, 204, "")
	assertState(automatic.ID, store.DeployActive, false)
	grant(old, store.GrantActionUse)
	assertState(pinned.ID, store.DeployStopped, true)
	do(tenant.ID, pinned.ID, pinProof, 204, "")
	assertState(pinned.ID, store.DeployStopped, false)
	do(tenant.ID, pinned.ID, pinProof, 409, "")
	var events []store.AuditEvent
	if err := r.st.DB().Where("action = ?", "platform.deployment.resume_scheduling").Order("id").Find(&events).Error; err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].TargetTenantID == nil || *events[0].TargetTenantID != tenant.ID ||
		events[0].ResourceID != fmt.Sprint(automatic.ID) || events[1].ResourceID != fmt.Sprint(pinned.ID) ||
		events[0].Reason != reason || events[0].CorrelationID != "platform-operation-test" || events[0].PrincipalKind != "platform_capability" {
		t.Fatalf("resume audit = %+v", events)
	}
}
