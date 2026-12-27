package api

import (
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

type tenantInvitationDTO struct {
	ID              uint      `json:"id"`
	TenantID        uint      `json:"tenant_id"`
	RecipientUserID uint      `json:"recipient_user_id"`
	Role            string    `json:"role"`
	ExpiresAt       time.Time `json:"expires_at"`
}

func tenantInvitationForAPI(row store.TenantInvitation) tenantInvitationDTO {
	return tenantInvitationDTO{row.ID, row.TenantID, row.RecipientUserID, row.Role, row.ExpiresAt}
}

func (a *apiHandlers) tenantInvitationRoutes(r chi.Router) {
	admin := r.With(sessionOnly, a.tenantRole(auth.TenantRoleAdmin))
	admin.Get("/tenant/invitations", a.listTenantInvitations)
	admin.Post("/tenant/invitations", a.issueTenantInvitation)
	admin.Delete("/tenant/invitations/{id}", a.revokeTenantInvitation)
	r.With(sessionOnly, a.tenantRole(auth.TenantRoleViewer)).Post("/tenant/invitations/accept", a.acceptTenantInvitation)
}

func tenantInvitationSessionHash(r *http.Request) string {
	id, _ := r.Context().Value(identityKey{}).(identity)
	if id.session != nil {
		return id.session.TokenHash
	}
	return ""
}

func (a *apiHandlers) listTenantInvitations(w http.ResponseWriter, r *http.Request) {
	var after uint64
	if value := r.URL.Query().Get("after"); value != "" {
		var err error
		after, err = strconv.ParseUint(value, 10, 53)
		if err != nil {
			writeTenantInvitationFieldError(w, "after")
			return
		}
	}
	rows, err := a.d.Store.ListTenantInvitations(tenantInvitationSessionHash(r), uint(after))
	if err != nil {
		a.writeTenantInvitationError(w, err)
		return
	}
	var next uint
	if len(rows) > store.TenantInvitationPageSize {
		rows = rows[:store.TenantInvitationPageSize]
		next = rows[len(rows)-1].ID
	}
	items := make([]tenantInvitationDTO, 0, len(rows))
	for _, row := range rows {
		items = append(items, tenantInvitationForAPI(row))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, struct {
		Items     []tenantInvitationDTO `json:"items"`
		NextAfter uint                  `json:"next_after,omitempty"`
	}{items, next})
}

func (a *apiHandlers) issueTenantInvitation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RecipientUserID uint   `json:"recipient_user_id"`
		Role            string `json:"role"`
	}
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	if req.RecipientUserID == 0 || uint64(req.RecipientUserID) > 1<<53-1 {
		writeTenantInvitationFieldError(w, "recipient_user_id")
		return
	}
	if !auth.TenantRoleAllows(req.Role, auth.TenantRoleViewer) {
		writeTenantInvitationFieldError(w, "role")
		return
	}
	row, token, err := a.d.Store.IssueTenantInvitation(tenantInvitationSessionHash(r), req.RecipientUserID, req.Role, middleware.GetReqID(r.Context()))
	if err != nil {
		a.writeTenantInvitationError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, struct {
		tenantInvitationDTO
		Code string `json:"code"`
	}{tenantInvitationForAPI(row), token})
}

func (a *apiHandlers) revokeTenantInvitation(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 53)
	if err != nil || id == 0 {
		writeTenantInvitationFieldError(w, "id")
		return
	}
	if err := a.d.Store.RevokeTenantInvitation(tenantInvitationSessionHash(r), uint(id), middleware.GetReqID(r.Context())); err != nil {
		a.writeTenantInvitationError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *apiHandlers) acceptTenantInvitation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	code := strings.TrimSpace(req.Code)
	if len(code) != 64 {
		writeTenantInvitationFieldError(w, "code")
		return
	}
	if _, err := hex.DecodeString(code); err != nil {
		writeTenantInvitationFieldError(w, "code")
		return
	}
	member, err := a.d.Store.AcceptTenantInvitation(tenantInvitationSessionHash(r), code, middleware.GetReqID(r.Context()))
	if err != nil {
		a.writeTenantInvitationError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, tenantMembershipDTOs([]store.TenantMembershipView{member})[0])
}

func writeTenantInvitationFieldError(w http.ResponseWriter, field string) {
	writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "invalid "+field, map[string]any{"field": field})
}

func (a *apiHandlers) writeTenantInvitationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeProductError(w, http.StatusNotFound, ErrorTenantInvitationNotFound, "tenant invitation not found", nil)
	case errors.Is(err, store.ErrTenantMembershipInactive), errors.Is(err, store.ErrTenantSuspended):
		a.writeTenantAuthError(w, err)
	case errors.Is(err, store.ErrTenantMemberExists), errors.Is(err, store.ErrAuditWriteFailed):
		a.writeTenantManagementError(w, err)
	default:
		writeErr(w, http.StatusInternalServerError, err)
	}
}
