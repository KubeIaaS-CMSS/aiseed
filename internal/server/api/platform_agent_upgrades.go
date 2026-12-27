package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/messages"
)

// The capability covers the same canonical node set as the upgrade service,
// along with the target artifacts and optional continuation source.
func agentUpgradeSnapshot(req dto.AgentUpgradeCreateRequest) string {
	nodes := slices.Clone(req.NodeUUIDs)
	slices.Sort(nodes)
	raw, _ := json.Marshal([]any{slices.Compact(nodes), req.ExpectedTargetVersion, req.ExpectedManifestFingerprint, req.SourceRunID})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (a *apiHandlers) writeAgentUpgradePreview(w http.ResponseWriter, preview dto.AgentUpgradePreview, source uint) {
	preview.TargetBuild = a.agentUpgradeBuildInfo(preview.TargetVersion)
	preview.CapabilitySnapshot = agentUpgradeSnapshot(dto.AgentUpgradeCreateRequest{
		NodeUUIDs: preview.NodeUUIDs, ExpectedTargetVersion: preview.TargetVersion,
		ExpectedManifestFingerprint: preview.ManifestFingerprint, SourceRunID: source,
	})
	writeJSON(w, http.StatusOK, preview)
}

func (a *apiHandlers) authorizeAgentUpgradeMutation(w http.ResponseWriter, r *http.Request, action string, run uint, node, snapshot string) (*http.Request, func(int, uint), bool) {
	proof, ok := a.verifiedPlatformNodeProof(r, action, node, r.Header.Get("X-Aiseed-Platform-Capability"))
	if !ok || proof.TargetUpgradeRunID != run || proof.TargetUpgradeSnapshot != snapshot {
		writeProductError(w, http.StatusForbidden, messages.ErrorForbidden, "an explicit platform upgrade capability is required", nil)
		return r, nil, false
	}
	audit, ok := a.platformAuditFields(w, r, 0, proof.Reason)
	if !ok {
		return r, nil, false
	}
	r = r.WithContext(platformNodePrincipal(r.Context(), action))
	resource := snapshot
	if run != 0 {
		resource = strconv.FormatUint(uint64(run), 10)
	}
	details := map[string]any{}
	if node != "" {
		details["node_uuid"] = node
	}
	if err := a.appendPlatformAudit(r, audit, "platform."+action, "agent_upgrade", resource, "REQUESTED", details); err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return r, nil, false
	}
	recordResult := func(status int, changedRun uint) {
		recorded := "REJECTED"
		if status >= 200 && status < 300 {
			recorded = "OK"
		} else if status >= 500 {
			recorded = "FAILED"
		}
		details["status"] = status
		if changedRun != 0 {
			details["run_id"] = changedRun
		}
		if err := a.appendPlatformAudit(r, audit, "platform."+action+".result", "agent_upgrade", resource, recorded, details); err != nil && a.d.Log != nil {
			a.d.Log.Error("could not record platform upgrade operation result", "action", action, "target", resource, "request_id", audit.CorrelationID, "err", err)
		}
	}
	return r, recordResult, true
}
