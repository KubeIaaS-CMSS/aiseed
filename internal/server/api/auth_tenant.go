package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/store"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// managementTenantSelected restricts selection sessions before any resource
// handler, including routes that do not use the tenant business middleware.
func managementTenantSelected(w http.ResponseWriter, r *http.Request, id identity) bool {
	if id.claims.TenantID != 0 {
		return true
	}
	if id.session != nil {
		switch r.Method + " " + resolveRequestPattern(r) {
		case "GET /api/v1/auth/me", "GET /api/v1/auth/tenants",
			"POST /api/v1/auth/tenant/switch", "POST /api/v1/auth/activity", "POST /api/v1/auth/password":
			return true
		}
		writeProductError(w, http.StatusConflict, ErrorTenantSwitchRequired, "select a tenant before using this resource", nil)
		return false
	}
	writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "tenant context required", nil)
	return false
}

type switchTenantRequest struct {
	TenantID uint `json:"tenant_id"`
}

type tenantMembershipDTO struct {
	TenantID    uint   `json:"tenant_id"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	TenantState string `json:"tenant_state"`
	Role        string `json:"role"`
	Status      string `json:"status"`
	Version     uint64 `json:"version"`
}

type tenantDTO struct {
	ID        uint      `json:"id"`
	Slug      string    `json:"slug"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func tenantDTOs(rows []store.Tenant) []tenantDTO {
	out := make([]tenantDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, tenantDTO{ID: row.ID, Slug: row.Slug, Name: row.Name, Status: row.Status, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt})
	}
	return out
}

func tenantMembershipDTOs(rows []store.TenantMembershipView) []tenantMembershipDTO {
	out := make([]tenantMembershipDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, tenantMembershipDTO{TenantID: row.TenantID, Slug: row.Slug, Name: row.Name, TenantState: row.TenantState, Role: row.Role, Status: row.Status, Version: row.Version})
	}
	return out
}

func (a *apiHandlers) tenants(w http.ResponseWriter, r *http.Request) {
	id, err := a.authenticateIdentity(r)
	if err != nil {
		a.writeManagementAuthError(w, err)
		return
	}
	memberships, err := a.d.Store.ListTenantMemberships(id.claims.UserID)
	if err != nil {
		a.writeManagementAuthError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"memberships": tenantMembershipDTOs(memberships), "active_tenant_id": id.claims.TenantID})
}

func (a *apiHandlers) switchTenant(w http.ResponseWriter, r *http.Request) {
	id, err := a.authenticateIdentity(r)
	if err != nil {
		a.writeManagementAuthError(w, err)
		return
	}
	var req switchTenantRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.TenantID == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "tenant_id must be positive", map[string]any{"field": "tenant_id"})
		return
	}
	membership, err := a.d.Store.TenantMembershipForUser(id.claims.UserID, req.TenantID)
	if err != nil {
		a.writeTenantAuthError(w, err)
		return
	}
	policy := a.sessionPolicy.Normalized()
	credential, session, err := a.d.Store.SwitchManagementSession(id.claims.SessionID, req.TenantID, membership.Version, policy.IdleTimeout)
	if err != nil {
		a.writeTenantAuthError(w, err)
		return
	}
	token, err := a.d.AuthSigner.Sign(auth.Claims{UserID: id.claims.UserID, Username: id.claims.Username, Role: id.claims.Role, TenantRole: membership.Role, TenantID: session.ActiveTenantID, MembershipVersion: session.MembershipVersion, SessionID: session.TokenHash})
	if err != nil {
		_ = a.d.Store.DeleteManagementSession(session.TokenHash)
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	a.setManagementCookie(w, r, credential, session.AbsoluteExpiresAt)
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "tenant_id": session.ActiveTenantID, "membership_version": session.MembershipVersion, "role": membership.Role})
}

func (a *apiHandlers) writeTenantAuthError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrTenantMembershipInactive):
		writeProductError(w, http.StatusForbidden, ErrorTenantMembershipInactive, "tenant membership is inactive", nil)
	case errors.Is(err, store.ErrTenantSuspended):
		writeProductError(w, http.StatusForbidden, ErrorTenantSuspended, "tenant is suspended", nil)
	case errors.Is(err, store.ErrNotFound):
		writeProductError(w, http.StatusNotFound, ErrorTenantMembershipRequired, "tenant membership required", nil)
	default:
		a.writeManagementAuthError(w, err)
	}
}

type tenantMemberRequest struct {
	Role   string `json:"role"`
	Status string `json:"status"`
}

type tenantCreateRequest struct {
	Slug  string `json:"slug"`
	Name  string `json:"name"`
	Owner uint   `json:"owner_user_id"`
}

type tenantStatusRequest struct {
	Status string `json:"status"`
}

type tenantQuotaRequest struct {
	Dimension string `json:"dimension"`
	Limit     int64  `json:"limit"`
}

type tenantGrantRequest struct {
	ResourceType string   `json:"resource_type"`
	ResourceID   uint     `json:"resource_id"`
	Actions      []string `json:"actions"`
}

type tenantGrantDTO struct {
	AllowedActions []string                   `json:"allowed_actions"`
	ID             uint                       `json:"id"`
	TenantID       uint                       `json:"tenant_id"`
	ResourceType   string                     `json:"resource_type"`
	ResourceID     uint                       `json:"resource_id"`
	Actions        store.ResourceGrantActions `json:"actions"`
	Status         string                     `json:"status"`
	ValidFrom      time.Time                  `json:"valid_from"`
	ValidUntil     *time.Time                 `json:"valid_until,omitempty"`
	CreatedBy      uint                       `json:"created_by"`
	Version        uint64                     `json:"version"`
	CreatedAt      time.Time                  `json:"created_at"`
	UpdatedAt      time.Time                  `json:"updated_at"`
}

func tenantGrantDTOFromStore(g store.TenantResourceGrant) tenantGrantDTO {
	return tenantGrantDTO{AllowedActions: g.NarrowActions(time.Now().UTC()), ID: g.ID, TenantID: g.TenantID, ResourceType: g.ResourceType, ResourceID: g.ResourceID, Actions: g.Actions, Status: g.Status, ValidFrom: g.ValidFrom, ValidUntil: g.ValidUntil, CreatedBy: g.CreatedBy, Version: g.Version, CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt}
}

func requestPrincipal(r *http.Request) (auth.Principal, bool) {
	return auth.PrincipalFromContext(r.Context())
}

func (a *apiHandlers) listTenantMembers(w http.ResponseWriter, r *http.Request) {
	p, ok := requestPrincipal(r)
	if !ok || p.TenantID == 0 {
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before using this resource", nil)
		return
	}
	rows, err := a.d.Store.ListTenantMembers(p.TenantID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": rows, "total": len(rows)})
}

func (a *apiHandlers) updateTenantMember(w http.ResponseWriter, r *http.Request) {
	p, ok := requestPrincipal(r)
	if !ok || p.TenantID == 0 {
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before using this resource", nil)
		return
	}
	id, err := strconv.ParseUint(chi.URLParam(r, "user_id"), 10, 32)
	if err != nil || id == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "user_id must be positive", map[string]any{"field": "user_id"})
		return
	}
	var req tenantMemberRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	row, err := a.d.Store.UpdateTenantMember(p.TenantID, uint(id), strings.TrimSpace(req.Role), strings.TrimSpace(req.Status), p.UserID)
	if err != nil {
		a.writeTenantManagementError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, row)
}

func (a *apiHandlers) listPlatformTenants(w http.ResponseWriter, r *http.Request) {
	ctx, ok := a.requirePlatformAuditContext(w, r, 0)
	if !ok {
		return
	}
	rows, err := a.d.Store.ListTenants()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := a.appendPlatformAudit(r, ctx, "platform.tenant.list", "tenant", "*", "OK", map[string]any{"count": len(rows)}); err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": tenantDTOs(rows), "total": len(rows)})
}

func (a *apiHandlers) createPlatformTenant(w http.ResponseWriter, r *http.Request) {
	ctx, ok := a.requirePlatformAuditContext(w, r, 0)
	if !ok {
		return
	}
	var req tenantCreateRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	p, _ := requestPrincipal(r)
	row, err := a.d.Store.CreatePlatformTenant(req.Slug, req.Name, req.Owner, store.AuditEvent{
		ActorTenantID: p.TenantID, ActorUserID: p.UserID, PrincipalKind: p.CredentialKind, Reason: ctx.Reason, CorrelationID: ctx.CorrelationID,
	})
	if err != nil {
		a.writeTenantManagementError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, tenantDTO{ID: row.ID, Slug: row.Slug, Name: row.Name, Status: row.Status, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt})
}

func (a *apiHandlers) updatePlatformTenant(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(chi.URLParam(r, "tenant_id"), 10, 32)
	if err != nil || id == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "tenant_id must be positive", map[string]any{"field": "tenant_id"})
		return
	}
	ctx, ok := a.requirePlatformAuditContext(w, r, uint(id))
	if !ok {
		return
	}
	var req tenantStatusRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	p, _ := requestPrincipal(r)
	if err := a.d.Store.UpdatePlatformTenantStatus(uint(id), strings.TrimSpace(req.Status), store.AuditEvent{
		ActorTenantID: p.TenantID, ActorUserID: p.UserID, PrincipalKind: p.CredentialKind, Reason: ctx.Reason, CorrelationID: ctx.CorrelationID,
	}); err != nil {
		a.writeTenantManagementError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tenant_id": uint(id), "status": strings.TrimSpace(req.Status)})
}

// platformAuditContext is the request-scoped evidence required for a
// platform operation that can inspect or mutate another tenant. The target is
// deliberately kept out of the ordinary tenant Principal so a query parameter
// cannot widen a normal resource request.
type platformAuditContext struct {
	TargetTenantID uint
	Reason         string
	CorrelationID  string
}

// requirePlatformAuditContext validates the explicit platform access fields.
// The caller appends the returned event only after the business operation has
// succeeded, so failed requests do not create misleading success records.
func (a *apiHandlers) requirePlatformAuditContext(w http.ResponseWriter, r *http.Request, target uint) (platformAuditContext, bool) {
	if target == 0 {
		raw := strings.TrimSpace(chi.URLParam(r, "tenant_id"))
		if raw == "" {
			raw = strings.TrimSpace(r.URL.Query().Get("target_tenant_id"))
		}
		if raw != "" {
			parsed, err := strconv.ParseUint(raw, 10, 32)
			if err != nil || parsed == 0 {
				writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "target_tenant_id must be positive", map[string]any{"field": "target_tenant_id"})
				return platformAuditContext{}, false
			}
			target = uint(parsed)
		}
	}
	reason := strings.TrimSpace(r.Header.Get("X-Aiseed-Access-Reason"))
	if reason == "" {
		reason = strings.TrimSpace(r.URL.Query().Get("reason"))
	}
	return a.platformAuditFields(w, r, target, reason)
}

func (a *apiHandlers) platformAuditFields(w http.ResponseWriter, r *http.Request, target uint, reason string) (platformAuditContext, bool) {
	p, ok := requestPrincipal(r)
	if !ok || p.Role != "admin" {
		writeProductError(w, http.StatusForbidden, ErrorAdministratorRequired, "administrator role required", nil)
		return platformAuditContext{}, false
	}
	if reason == "" {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "platform access reason is required", map[string]any{"field": "reason"})
		return platformAuditContext{}, false
	}
	if len(reason) > 512 {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "platform access reason is too long", map[string]any{"field": "reason", "max": 512})
		return platformAuditContext{}, false
	}
	if strings.ContainsFunc(reason, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
	}) {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "platform access reason must be on one line", map[string]any{"field": "reason"})
		return platformAuditContext{}, false
	}
	corr := strings.TrimSpace(r.Header.Get("X-Correlation-ID"))
	if corr == "" {
		corr = middleware.GetReqID(r.Context())
	}
	if corr == "" {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "request or correlation id is required", map[string]any{"field": "correlation_id"})
		return platformAuditContext{}, false
	}
	if len(corr) > 128 {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "correlation id is too long", map[string]any{"field": "correlation_id", "max": 128})
		return platformAuditContext{}, false
	}
	if strings.ContainsFunc(corr, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_.:/", r))
	}) {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "invalid correlation id", map[string]any{"field": "correlation_id"})
		return platformAuditContext{}, false
	}
	if target != 0 {
		if _, err := a.d.Store.TenantByID(target); err != nil {
			writeStoreErr(w, err)
			return platformAuditContext{}, false
		}
	}
	return platformAuditContext{TargetTenantID: target, Reason: reason, CorrelationID: corr}, true
}

func (a *apiHandlers) appendPlatformAudit(r *http.Request, ctx platformAuditContext, action, resourceType, resourceID, result string, details map[string]any) error {
	p, ok := requestPrincipal(r)
	if !ok {
		return store.ErrTenantContextRequired
	}
	var target *uint
	if ctx.TargetTenantID != 0 {
		target = &ctx.TargetTenantID
	}
	auditDetails, err := storeAuditDetails(details)
	if err != nil {
		return err
	}
	return a.d.Store.AppendAuditEvent(&store.AuditEvent{
		TenantID:       ctx.TargetTenantID,
		ActorTenantID:  p.TenantID,
		TargetTenantID: target,
		ActorUserID:    p.UserID,
		PrincipalKind:  p.CredentialKind,
		Action:         action,
		ResourceType:   resourceType,
		ResourceID:     resourceID,
		ResultCode:     result,
		CorrelationID:  ctx.CorrelationID,
		Reason:         ctx.Reason,
		Details:        auditDetails,
	})
}

// storeAuditDetails keeps the API package from constructing ad-hoc JSON that
// could accidentally include credentials. The store still validates the final
// structured object before persisting it.
func storeAuditDetails(details map[string]any) (string, error) {
	if len(details) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(details)
	return string(raw), err
}

func (a *apiHandlers) listTenantQuotas(w http.ResponseWriter, r *http.Request) {
	p, ok := requestPrincipal(r)
	if !ok || p.TenantID == 0 {
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before using this resource", nil)
		return
	}
	rows, err := a.d.Store.ListTenantQuotas(p.TenantID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": rows, "total": len(rows)})
}

func (a *apiHandlers) setTenantQuota(w http.ResponseWriter, r *http.Request) {
	p, ok := requestPrincipal(r)
	if !ok || p.TenantID == 0 {
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before using this resource", nil)
		return
	}
	var req tenantQuotaRequest
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	if req.Limit < 0 {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "limit must be non-negative", map[string]any{"field": "limit"})
		return
	}
	dimension := strings.TrimSpace(req.Dimension)
	if err := a.d.Store.SetTenantQuota(p.TenantID, dimension, req.Limit, p.UserID); errors.Is(err, store.ErrTenantQuotaDimension) {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "unsupported quota dimension", map[string]any{"field": "dimension"})
		return
	} else if err != nil {
		a.writeTenantManagementError(w, err)
		return
	}
	policy, usage, err := a.d.Store.TenantQuota(p.TenantID, dimension)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dimension": policy.Dimension, "limit": policy.Limit, "reserved": usage.Reserved, "running": usage.Running})
}

func (a *apiHandlers) listTenantGrants(w http.ResponseWriter, r *http.Request) {
	p, ok := requestPrincipal(r)
	if !ok || p.TenantID == 0 {
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before using this resource", nil)
		return
	}
	rows, err := a.d.Store.ListTenantResourceGrants(p.TenantID, r.URL.Query().Get("resource_type"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	items := make([]tenantGrantDTO, 0, len(rows))
	for _, row := range rows {
		items = append(items, tenantGrantDTOFromStore(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (a *apiHandlers) putTenantGrant(w http.ResponseWriter, r *http.Request) {
	p, ok := requestPrincipal(r)
	if !ok || p.TenantID == 0 {
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before using this resource", nil)
		return
	}
	var req tenantGrantRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	grant, err := a.d.Store.NarrowTenantResourceGrantAs(p, req.ResourceID, strings.TrimSpace(req.ResourceType), req.Actions, middleware.GetReqID(r.Context()))
	if err != nil {
		a.writeTenantManagementError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tenantGrantDTOFromStore(*grant))
}

func (a *apiHandlers) deleteTenantGrant(w http.ResponseWriter, r *http.Request) {
	p, ok := requestPrincipal(r)
	if !ok || p.TenantID == 0 {
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before using this resource", nil)
		return
	}
	id, err := strconv.ParseUint(chi.URLParam(r, "resource_id"), 10, 32)
	if err != nil || id == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "resource_id must be positive", map[string]any{"field": "resource_id"})
		return
	}
	if err := a.d.Store.RevokeTenantResourceAs(p, uint(id), strings.TrimSpace(r.URL.Query().Get("resource_type")), middleware.GetReqID(r.Context())); err != nil {
		a.writeTenantManagementError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *apiHandlers) writeTenantManagementError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrAuditWriteFailed):
		writeErr(w, http.StatusServiceUnavailable, err)
	case errors.Is(err, store.ErrGrantScopeExpansion):
		writeProductError(w, http.StatusForbidden, messages.ErrorForbidden, "the requested grant exceeds the tenant's current authorization", nil)
	case errors.Is(err, store.ErrTenantMemberExists):
		writeProductError(w, http.StatusConflict, ErrorTenantMemberExists, "tenant member already exists", nil)
	case errors.Is(err, store.ErrTenantLastAdmin):
		writeProductError(w, http.StatusConflict, ErrorTenantLastAdmin, "tenant must retain an administrator", nil)
	case errors.Is(err, store.ErrTenantRecoveryAdmin):
		writeProductError(w, http.StatusConflict, ErrorTenantRecoveryAdmin, "the local recovery administrator must retain access to the default tenant", nil)
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrGrantNotFound):
		writeProductError(w, http.StatusNotFound, ErrorTenantResourceNotFound, "tenant resource not found", nil)
	case errors.Is(err, store.ErrTenantMembershipInactive), errors.Is(err, store.ErrTenantSuspended):
		a.writeTenantAuthError(w, err)
	default:
		writeErr(w, http.StatusBadRequest, err)
	}
}

type tenantManagementDescriptor struct {
	TenantID            uint     `json:"tenant_id"`
	Members             bool     `json:"members"`
	CreateLocalAccounts bool     `json:"create_local_accounts"`
	ManageInvitations   bool     `json:"manage_invitations"`
	AcceptInvitations   bool     `json:"accept_invitations"`
	Quotas              bool     `json:"quotas"`
	Grants              bool     `json:"grants"`
	Audit               bool     `json:"audit"`
	Platform            bool     `json:"platform"`
	Roles               []string `json:"roles"`
	MemberStatuses      []string `json:"member_statuses"`
	PlatformStatuses    []string `json:"platform_statuses"`
}

// tenantManagement describes server-authorized controls. It does not grant
// access: the target routes independently revalidate membership and scope.
func (a *apiHandlers) tenantManagement(w http.ResponseWriter, r *http.Request) {
	p, _ := requestPrincipal(r)
	admin := auth.TenantRoleAllows(p.TenantRole, auth.TenantRoleAdmin)
	id, _ := r.Context().Value(identityKey{}).(identity)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, tenantManagementDescriptor{
		TenantID: p.TenantID, Members: admin, Quotas: admin, Grants: admin, Audit: true,
		CreateLocalAccounts: admin && id.session != nil,
		ManageInvitations:   admin && id.session != nil,
		AcceptInvitations:   id.session != nil,
		Platform:            auth.IsPlatformAdmin(p.Role) && id.session != nil,
		Roles:               []string{auth.TenantRoleViewer, auth.TenantRoleOperator, auth.TenantRoleAdmin},
		MemberStatuses:      []string{store.MembershipStatusActive, store.MembershipStatusSuspended, store.MembershipStatusLocked},
		PlatformStatuses:    []string{store.TenantStatusActive, store.TenantStatusSuspended},
	})
}
