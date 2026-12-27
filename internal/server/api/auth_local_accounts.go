package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5/middleware"

	"aiseed.ai/aiseed/internal/server/auth"
)

type tenantLocalAccountRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

func (a *apiHandlers) createTenantLocalAccount(w http.ResponseWriter, r *http.Request) {
	var req tenantLocalAccountRequest
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	role := strings.TrimSpace(req.Role)
	if !auth.TenantRoleAllows(role, auth.TenantRoleViewer) {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "invalid tenant role", map[string]any{"field": "role"})
		return
	}
	p, _ := requestPrincipal(r)
	row, err := a.d.Store.CreateTenantLocalAccount(p, req.Username, req.Password, role, middleware.GetReqID(r.Context()))
	switch {
	case err == nil:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusCreated, row)
	case errors.Is(err, auth.ErrPasswordPolicy):
		writePasswordPolicyError(w, err)
	case errors.Is(err, storeErrLocalAccountNameInvalid):
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "invalid local account username", map[string]any{"field": "username"})
	case errors.Is(err, storeErrTenantMembershipInactive), errors.Is(err, storeErrTenantSuspended), errors.Is(err, storeErrNotFound):
		a.writeTenantAuthError(w, err)
	case errors.Is(err, storeErrTenantMemberExists), errors.Is(err, storeErrAuditWriteFailed):
		a.writeTenantManagementError(w, err)
	default:
		writeErr(w, http.StatusInternalServerError, err)
	}
}
