package api

import (
	"errors"
	"net/http"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/store"
	"github.com/go-chi/chi/v5"
)

func deploymentGrantDrainView(r *http.Request, dep *store.Deployment, insts []store.Instance) *dto.DeploymentGrantDrain {
	if !dep.ExpansionBlocked || dep.ExpansionBlockReason != store.GrantDrainMessage {
		return nil
	}
	view := &dto.DeploymentGrantDrain{}
	for _, instance := range insts {
		if instance.GrantDrainStartedAt == nil {
			continue
		}
		if instance.State == proto.InstDraining {
			view.Draining++
		} else {
			view.PendingCleanup++
		}
	}
	p, ok := requestPrincipal(r)
	id, _ := r.Context().Value(identityKey{}).(identity)
	if ok && p.TenantID == dep.TenantID && auth.IsPlatformAdmin(p.Role) && id.session != nil &&
		view.Draining == 0 && view.PendingCleanup == 0 && (dep.State == store.DeployActive || dep.State == store.DeployStopped) {
		view.ResumeTenantID = dep.TenantID
	}
	return view
}

func (a *apiHandlers) resumePlatformDeployment(w http.ResponseWriter, r *http.Request) {
	scope, ok := verifiedPlatformAuditContext(r)
	p, hasPrincipal := requestPrincipal(r)
	if !ok || !hasPrincipal || scope.TargetTenantID == 0 {
		writeProductError(w, http.StatusForbidden, messages.ErrorForbidden, "an explicit deployment-scoped platform capability is required", nil)
		return
	}
	id := parseUint(chi.URLParam(r, "id"))
	err := a.deployments().ResumeScheduling(r.Context(), scope.TargetTenantID, id, store.AuditEvent{
		ActorTenantID: p.TenantID, ActorUserID: p.UserID, PrincipalKind: p.CredentialKind,
		Reason: scope.Reason, CorrelationID: scope.CorrelationID,
	})
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, store.ErrDeploymentGrantCleanupPending):
		writeProductError(w, http.StatusConflict, messages.ErrorDeploymentGrantCleanupPending, "affected instances still await cleanup confirmation", nil)
	case errors.Is(err, store.ErrDeploymentGrantPlacement):
		writeProductError(w, http.StatusConflict, messages.ErrorDeploymentGrantPlacement, "no currently authorized placement matches the deployment", nil)
	case errors.Is(err, store.ErrStateChanged), errors.Is(err, store.ErrTenantSuspended):
		writeErr(w, http.StatusConflict, err)
	case errors.Is(err, store.ErrAuditWriteFailed):
		writeErr(w, http.StatusServiceUnavailable, store.ErrAuditWriteFailed)
	default:
		writeStoreErr(w, err)
	}
}

// forceStopPlatformDeployment is the audited escape hatch for a deployment
// left in controlled drain after a tenant resource grant was revoked.
func (a *apiHandlers) forceStopPlatformDeployment(w http.ResponseWriter, r *http.Request) {
	scope, ok := verifiedPlatformAuditContext(r)
	if !ok || scope.TargetTenantID == 0 {
		writeProductError(w, http.StatusForbidden, messages.ErrorForbidden, "an explicit tenant-scoped platform capability is required", nil)
		return
	}
	id := parseUint(chi.URLParam(r, "id"))
	if id == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "deployment id must be positive", map[string]any{"field": "id"})
		return
	}
	p, ok := requestPrincipal(r)
	if !ok {
		writeProductError(w, http.StatusForbidden, messages.ErrorForbidden, "platform principal required", nil)
		return
	}
	if err := a.d.Store.ForceStopDeploymentForTenantWithAudit(scope.TargetTenantID, id, store.AuditEvent{
		ActorTenantID: p.TenantID, ActorUserID: p.UserID, PrincipalKind: p.CredentialKind,
		Reason: scope.Reason, CorrelationID: scope.CorrelationID,
	}); err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"deployment_id": id, "status": "stopping"})
}
