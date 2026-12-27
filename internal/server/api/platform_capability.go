package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/messages"
)

type verifiedPlatformScopeKey struct{}

func (a *apiHandlers) issuePlatformCapability(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action                string `json:"action"`
		TargetTenantID        uint   `json:"target_tenant_id"`
		TargetNodeUUID        string `json:"target_node_uuid"`
		TargetUpgradeRunID    uint   `json:"target_upgrade_run_id"`
		TargetUpgradeSnapshot string `json:"target_upgrade_snapshot"`
		Reason                string `json:"reason"`
	}
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	req.Reason = strings.TrimSpace(req.Reason)
	capability := auth.PlatformCapability{
		Action: req.Action, TargetTenantID: req.TargetTenantID, TargetNodeUUID: req.TargetNodeUUID,
		TargetUpgradeRunID: req.TargetUpgradeRunID, TargetUpgradeSnapshot: req.TargetUpgradeSnapshot, Reason: req.Reason,
	}
	if !capability.ValidTarget() {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "invalid platform action or target", map[string]any{"field": "action"})
		return
	}
	ctx, ok := a.platformAuditFields(w, r, req.TargetTenantID, req.Reason)
	if !ok {
		return
	}
	id, _ := r.Context().Value(identityKey{}).(identity)
	if id.session == nil || a.d.AuthSigner == nil {
		writeProductError(w, http.StatusForbidden, messages.ErrorForbidden, "a live management session is required", nil)
		return
	}
	var terminal *terminalPreflightView
	if req.TargetNodeUUID != "" && req.Action != auth.PlatformAgentUpgradeRelease {
		node, err := a.d.Store.NodeByUUID(req.TargetNodeUUID)
		if err != nil {
			writeStoreErr(w, err)
			return
		}
		if req.Action == auth.PlatformHostTerminal {
			preflight := a.terminalPreflight(node.UUID, node.RuntimeDriver)
			terminal = &preflight
		}
	}
	p, _ := requestPrincipal(r)
	deadline := time.Now().UTC().Add(auth.PlatformCapabilityLifetime)
	if id.session.ExpiresAt.Before(deadline) {
		deadline = id.session.ExpiresAt
	}
	if id.session.AbsoluteExpiresAt.Before(deadline) {
		deadline = id.session.AbsoluteExpiresAt
	}
	capability.ActorUserID, capability.ActorTenantID = p.UserID, p.TenantID
	capability.SessionID, capability.MembershipVersion = id.session.TokenHash, p.MembershipVersion
	capability.ExpiresAt = deadline.Unix()
	proof, err := a.d.AuthSigner.SignPlatformCapability(capability)
	if err != nil {
		a.writeManagementAuthError(w, err)
		return
	}
	details := map[string]any{"expires_at": deadline.Unix()}
	if req.TargetNodeUUID != "" {
		details["node_uuid"] = req.TargetNodeUUID
	}
	if req.TargetUpgradeRunID != 0 {
		details["run_id"] = req.TargetUpgradeRunID
	}
	if req.TargetUpgradeSnapshot != "" {
		details["snapshot"] = req.TargetUpgradeSnapshot
	}
	if err := a.appendPlatformAudit(r, ctx, "platform.capability.issue", "platform_action", req.Action, "OK", details); err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, platformCapabilityResponse{
		Capability: proof, ExpiresAt: time.Unix(deadline.Unix(), 0).UTC(),
		Action: req.Action, TargetTenantID: req.TargetTenantID, Terminal: terminal,
	})
}

type platformCapabilityResponse struct {
	Capability     string                 `json:"capability"`
	ExpiresAt      time.Time              `json:"expires_at"`
	Action         string                 `json:"action"`
	TargetTenantID uint                   `json:"target_tenant_id"`
	Terminal       *terminalPreflightView `json:"terminal,omitempty"`
}

// platformCapability never authenticates on its own. managementAuth first
// revalidates the source session, tenant and membership on every operation.
func (a *apiHandlers) platformCapability(action string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, ok := a.requirePlatformAuditContext(w, r, 0)
			if !ok {
				return
			}
			if !auth.ValidPlatformCapabilityTarget(action, ctx.TargetTenantID) {
				writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "invalid platform action target", map[string]any{"field": "target_tenant_id"})
				return
			}
			id, _ := r.Context().Value(identityKey{}).(identity)
			p, _ := requestPrincipal(r)
			if id.session == nil || a.d.AuthSigner == nil {
				writeProductError(w, http.StatusForbidden, messages.ErrorForbidden, "a live management session is required", nil)
				return
			}
			proof, err := a.d.AuthSigner.VerifyPlatformCapability(r.Header.Get("X-Aiseed-Platform-Capability"))
			if err != nil || proof.ActorUserID != p.UserID || proof.ActorTenantID != p.TenantID || proof.SessionID != id.session.TokenHash || proof.MembershipVersion != p.MembershipVersion || proof.Action != action || proof.TargetTenantID != ctx.TargetTenantID || proof.Reason != ctx.Reason {
				writeProductError(w, http.StatusForbidden, messages.ErrorForbidden, "an explicit platform capability is required", nil)
				return
			}
			p.CredentialKind = "platform_capability"
			p.Capabilities = []string{action}
			w.Header().Set("Cache-Control", "no-store")
			verified := context.WithValue(auth.WithPrincipal(r.Context(), p), verifiedPlatformScopeKey{}, ctx)
			next.ServeHTTP(w, r.WithContext(verified))
		})
	}
}
