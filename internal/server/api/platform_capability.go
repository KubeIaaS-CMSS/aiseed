package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/messages"
)

type verifiedPlatformScopeKey struct{}

func verifiedPlatformAuditContext(r *http.Request) (platformAuditContext, bool) {
	ctx, ok := r.Context().Value(verifiedPlatformScopeKey{}).(platformAuditContext)
	return ctx, ok
}

func (a *apiHandlers) issuePlatformCapability(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action                string `json:"action"`
		TargetTenantID        uint   `json:"target_tenant_id"`
		TargetDeploymentID    uint   `json:"target_deployment_id"`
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
		TargetDeploymentID: req.TargetDeploymentID,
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
	if req.TargetDeploymentID != 0 {
		details["deployment_id"] = req.TargetDeploymentID
	}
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
		Action: req.Action, TargetTenantID: req.TargetTenantID, TargetDeploymentID: req.TargetDeploymentID, Terminal: terminal,
	})
}

type platformCapabilityResponse struct {
	Capability         string                 `json:"capability"`
	ExpiresAt          time.Time              `json:"expires_at"`
	Action             string                 `json:"action"`
	TargetTenantID     uint                   `json:"target_tenant_id"`
	TargetDeploymentID uint                   `json:"target_deployment_id,omitempty"`
	Terminal           *terminalPreflightView `json:"terminal,omitempty"`
}

// platformCapability never authenticates on its own. managementAuth first
// revalidates the source session, tenant and membership on every operation.
func (a *apiHandlers) platformCapability(action string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Browser headers cannot carry arbitrary Unicode. Resume can use
			// the reason already supplied when the signed proof was issued.
			if action == auth.PlatformDeploymentResume && a.d.AuthSigner != nil &&
				r.Header.Get("X-Aiseed-Access-Reason") == "" && r.URL.Query().Get("reason") == "" {
				if proof, err := a.d.AuthSigner.VerifyPlatformCapability(r.Header.Get("X-Aiseed-Platform-Capability")); err == nil {
					r = r.Clone(r.Context())
					r.Header.Set("X-Aiseed-Access-Reason", proof.Reason)
				}
			}
			ctx, ok := a.requirePlatformAuditContext(w, r, 0)
			if !ok {
				a.appendPlatformAuditFailure(r, 0, "platform.capability.denied", "platform_action", action, "DENIED", map[string]any{"reason": "audit_context_invalid"})
				return
			}
			if !auth.ValidPlatformCapabilityTarget(action, ctx.TargetTenantID) {
				a.appendPlatformAuditFailure(r, ctx.TargetTenantID, "platform.capability.denied", "platform_action", action, "DENIED", map[string]any{"reason": "target_invalid"})
				writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "invalid platform action target", map[string]any{"field": "target_tenant_id"})
				return
			}
			id, _ := r.Context().Value(identityKey{}).(identity)
			p, _ := requestPrincipal(r)
			if id.session == nil || a.d.AuthSigner == nil {
				a.appendPlatformAuditFailure(r, ctx.TargetTenantID, "platform.capability.denied", "platform_action", action, "DENIED", map[string]any{"reason": "session_unavailable"})
				writeProductError(w, http.StatusForbidden, messages.ErrorForbidden, "a live management session is required", nil)
				return
			}
			proof, err := a.d.AuthSigner.VerifyPlatformCapability(r.Header.Get("X-Aiseed-Platform-Capability"))
			if err == nil && action == auth.PlatformDeploymentResume && proof.TargetDeploymentID != parseUint(chi.URLParam(r, "id")) {
				err = auth.ErrInvalidToken
			}
			if err != nil || proof.ActorUserID != p.UserID || proof.ActorTenantID != p.TenantID || proof.SessionID != id.session.TokenHash || proof.MembershipVersion != p.MembershipVersion || proof.Action != action || proof.TargetTenantID != ctx.TargetTenantID || proof.Reason != ctx.Reason {
				a.appendPlatformAuditFailure(r, ctx.TargetTenantID, "platform.capability.denied", "platform_action", action, "DENIED", map[string]any{"reason": "proof_invalid"})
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

// platformCapabilityMutation adds the request/result audit pair required for
// global platform mutations. The capability middleware proves the scope; this
// wrapper records the business operation around the handler itself.
func (a *apiHandlers) platformCapabilityMutation(action, resourceID string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		protected := a.platformCapability(action)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, ok := verifiedPlatformAuditContext(r)
			if !ok {
				writeProductError(w, http.StatusForbidden, messages.ErrorForbidden, "platform audit context is required", nil)
				return
			}
			if err := a.appendPlatformAudit(r, ctx, "platform."+action, "platform", resourceID, "REQUESTED", nil); err != nil {
				writeErr(w, http.StatusServiceUnavailable, err)
				return
			}
			result := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(result, r)
			status := result.Status()
			code := "REJECTED"
			if status >= 200 && status < 300 {
				code = "OK"
			} else if status == 0 || status >= 500 {
				code = "FAILED"
			}
			if err := a.appendPlatformAudit(r, ctx, "platform."+action+".result", "platform", resourceID, code, map[string]any{"status": status}); err != nil && a.d.Log != nil {
				a.d.Log.Error("could not record platform operation result", "action", action, "resource", resourceID, "request_id", ctx.CorrelationID, "err", err)
			}
		}))
		return protected
	}
}
