package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/server/messages"
)

type platformLocalAccountDTO struct {
	UserID   uint   `json:"user_id"`
	Username string `json:"username"`
	Status   string `json:"status"`
}

func (a *apiHandlers) listPlatformTenantLocalAccounts(w http.ResponseWriter, r *http.Request) {
	scope, ok := r.Context().Value(verifiedPlatformScopeKey{}).(platformAuditContext)
	if !ok || scope.TargetTenantID == 0 {
		writeProductError(w, http.StatusForbidden, messages.ErrorForbidden, "an explicit platform capability is required", nil)
		return
	}
	var after uint64
	if raw := r.URL.Query().Get("after"); raw != "" {
		var err error
		if after, err = strconv.ParseUint(raw, 10, 32); err != nil || after == 0 {
			writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "after must be a positive user identifier", map[string]any{"field": "after"})
			return
		}
	}
	rows, next, err := a.d.Store.TenantLocalAccountsPage(scope.TargetTenantID, uint(after))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := a.appendPlatformAudit(r, scope, "platform.account.list", "user", "*", "OK", map[string]any{"count": len(rows)}); err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	items := make([]platformLocalAccountDTO, 0, len(rows))
	for _, row := range rows {
		items = append(items, platformLocalAccountDTO{UserID: row.ID, Username: row.Username, Status: row.LoginStatus})
	}
	writeJSON(w, http.StatusOK, struct {
		Items     []platformLocalAccountDTO `json:"items"`
		NextAfter uint                      `json:"next_after,omitempty"`
		Statuses  []string                  `json:"statuses"`
	}{items, next, localAccountStatuses})
}

func (a *apiHandlers) updatePlatformTenantLocalAccount(w http.ResponseWriter, r *http.Request) {
	scope, ok := r.Context().Value(verifiedPlatformScopeKey{}).(platformAuditContext)
	if !ok || scope.TargetTenantID == 0 {
		writeProductError(w, http.StatusForbidden, messages.ErrorForbidden, "an explicit platform capability is required", nil)
		return
	}
	id, err := strconv.ParseUint(chi.URLParam(r, "user_id"), 10, 32)
	if err != nil || id == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "user_id must be positive", map[string]any{"field": "user_id"})
		return
	}
	var req tenantStatusRequest
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	actor, _ := requestPrincipal(r)
	err = a.d.Store.UpdatePlatformTenantLocalAccountStatus(scope.TargetTenantID, uint(id), strings.TrimSpace(req.Status), auditEvent{
		ActorTenantID: actor.TenantID, ActorUserID: actor.UserID, PrincipalKind: actor.CredentialKind, Reason: scope.Reason, CorrelationID: scope.CorrelationID,
	})
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, storeErrLocalAccountStatusInvalid):
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "invalid account status", map[string]any{"field": "status"})
	case errors.Is(err, storeErrNotFound), errors.Is(err, storeErrTenantLastAdmin), errors.Is(err, storeErrAuditWriteFailed):
		a.writeTenantManagementError(w, err)
	default:
		writeErr(w, http.StatusInternalServerError, err)
	}
}
