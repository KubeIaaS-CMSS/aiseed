package api

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/store"
)

// apiKeyScopeRequest is the scope part of creating or editing a key.
// AllDeployments left out means "every deployment" exactly when no
// deployment is named, so a client that predates scopes keeps working.
type apiKeyScopeRequest struct {
	AllDeployments *bool  `json:"all_deployments"`
	DeploymentIDs  []uint `json:"deployment_ids"`
}

// scope validates the request's shape; whether the deployments exist is the
// store's to check, in the same transaction as the write.
func (req apiKeyScopeRequest) scope(w http.ResponseWriter) (store.APIKeyScope, bool) {
	all := len(req.DeploymentIDs) == 0
	if req.AllDeployments != nil {
		all = *req.AllDeployments
	}
	if all == (len(req.DeploymentIDs) > 0) {
		writeProductError(w, http.StatusBadRequest, ErrorAPIKeyScopeInvalid,
			"name deployment_ids for a key limited to some deployments, or none with all_deployments", nil)
		return store.APIKeyScope{}, false
	}
	for _, id := range req.DeploymentIDs {
		if id == 0 {
			writeProductError(w, http.StatusBadRequest, ErrorAPIKeyScopeInvalid, "deployment IDs must be positive", nil)
			return store.APIKeyScope{}, false
		}
	}
	return store.APIKeyScope{Restricted: !all, DeploymentIDs: req.DeploymentIDs}, true
}

// writeAPIKeyScopeError maps a store refusal of a scope.
func writeAPIKeyScopeError(w http.ResponseWriter, err error) {
	var unknown *store.UnknownDeploymentsError
	switch {
	case errors.Is(err, store.ErrAPIKeyExpiryInvalid):
		writeAPIKeyExpiryError(w)
	case errors.As(err, &unknown):
		writeProductError(w, http.StatusBadRequest, ErrorAPIKeyDeploymentUnknown, err.Error(), map[string]any{"ids": unknown.IDs})
	case errors.Is(err, store.ErrAPIKeyScopeEmpty):
		writeProductError(w, http.StatusBadRequest, ErrorAPIKeyScopeInvalid, err.Error(), nil)
	case errors.Is(err, store.ErrNotFound):
		writeProductError(w, http.StatusNotFound, ErrorAPIKeyNotFound, "no live API key has this prefix", nil)
	default:
		writeErr(w, http.StatusInternalServerError, err)
	}
}

func writeAPIKeyExpiryError(w http.ResponseWriter) {
	writeProductError(w, http.StatusBadRequest, ErrorAPIKeyExpiryInvalid,
		"expires_at must be an RFC3339 timestamp in the allowed future range", map[string]any{"max": store.MaxTokenExpiryDays})
}

func (a *apiHandlers) apiKeyDTOs(r *http.Request, now time.Time) ([]dto.APIKey, error) {
	claims, _ := a.claimsFromRequest(r)
	var keys []store.APIKey
	var err error
	if claims.TenantID == 0 {
		return nil, store.ErrTenantContextRequired
	}
	tenantAdmin := auth.TenantRoleAllows(claims.TenantRole, auth.TenantRoleAdmin)
	if tenantAdmin {
		keys, err = a.d.Store.ListAPIKeysForTenant(claims.TenantID)
	} else {
		keys, err = a.d.Store.UserAPIKeysForTenant(claims.UserID, claims.TenantID)
	}
	if err != nil {
		return nil, err
	}
	grants, err := a.d.Store.APIKeyGrantsForTenant(claims.TenantID)
	if err != nil {
		return nil, err
	}
	classes, err := a.d.Store.PriorityClasses()
	if err != nil {
		return nil, err
	}
	names := make(map[uint]string, len(classes))
	for _, c := range classes {
		names[c.ID] = c.Name
	}
	out := make([]dto.APIKey, 0, len(keys))
	_, maxExpiry := store.TokenExpiryBounds(now)
	canWrite := tokenAllowsWrite(requestToken(r)) && !isAssistantRead(r)
	for _, k := range keys {
		deployments := make([]dto.APIKeyDeployment, 0, len(grants[k.ID]))
		for _, g := range grants[k.ID] {
			deployments = append(deployments, dto.APIKeyDeployment{ID: g.DeploymentID, Name: g.Name, ServedName: g.ServedName})
		}
		status := "active"
		if k.RevokedAt != nil {
			status = "revoked"
		} else if k.SuspendedAt != nil {
			status = "suspended"
		} else if k.ExpiredAt(now) {
			status = "expired"
		}
		// Scope can still be changed for accepted batches after the key
		// expires. Expiry does not add new restrictions to management.
		unrevoked := k.RevokedAt == nil
		canManage := canWrite && unrevoked
		var remaining *int64
		if unrevoked {
			remaining = tokenRemaining(k.ExpiresAt, now)
		}
		actions := dto.APIKeyActions{
			EditScope: canManage, EditPriority: canManage && tenantAdmin, Revoke: canManage,
			EditAdmission: canManage && tenantAdmin,
			Suspend:       canManage && status == "active",
			Resume:        canManage && status == "suspended",
		}
		if minimum, ok := k.RenewalMinimum(now); canManage && ok && minimum.Before(maxExpiry) {
			actions.RenewExpiry = &dto.APIKeyRenewExpiry{
				TokenExpiryPolicy:    dto.TokenExpiryPolicy{MinExclusive: minimum, MaxInclusive: maxExpiry},
				RequiresConfirmation: k.ExpiredAt(now),
			}
		}
		out = append(out, dto.APIKey{
			ID:     k.ID,
			UserID: k.UserID,
			Name:   k.Name, Prefix: k.Prefix, LastUsed: utcTimePtr(k.LastUsed), Created: utcTime(k.CreatedAt), Revoked: utcTimePtr(k.RevokedAt),
			SuspendedAt: utcTimePtr(k.SuspendedAt),
			ExpiresAt:   utcTimePtr(k.ExpiresAt), RemainingSeconds: remaining, Status: status,
			Actions:        actions,
			AllDeployments: !k.Restricted, Deployments: deployments, Priority: apiKeyPriorityDTO(k, names),
			MaxConcurrent: k.MaxConcurrent, MaxRPM: k.MaxRPM,
		})
	}
	return out, nil
}

func (a *apiHandlers) listAPIKeys(w http.ResponseWriter, r *http.Request) {
	expiry, err := listValues(r, "expiry", []string{"expiring"})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	now := time.Now().UTC()
	out, err := a.apiKeyDTOs(r, now)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if expiry["expiring"] {
		filtered := make([]dto.APIKey, 0, len(out))
		for _, item := range out {
			if item.Revoked == nil && tokenIsExpiring(item.ExpiresAt, now) {
				filtered = append(filtered, item)
			}
		}
		out = filtered
	}
	claims, authed := a.claimsFromRequest(r)
	minimum, maximum := store.TokenExpiryBounds(now)
	writeJSON(w, http.StatusOK, dto.APIKeyList{List: dto.NewList(out),
		ExpiryPolicy: dto.TokenExpiryPolicy{MinExclusive: minimum, MaxInclusive: maximum},
		// The same gate as the create handler's admission guard plus the
		// caller's write capability, so the dialog only offers the fields
		// to a caller that could actually state them.
		CreateAdmission: authed && auth.TenantRoleAllows(claims.TenantRole, auth.TenantRoleAdmin) && tokenAllowsWrite(requestToken(r)) && !isAssistantRead(r),
	})
}

func (a *apiHandlers) createAPIKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		apiKeyScopeRequest
		ExpiresAt json.RawMessage `json:"expires_at"`
		// Priority binds the new key's requests to a class; only an
		// administrator may state it.
		Priority *dto.APIKeyPriority `json:"priority"`
		// MaxConcurrent and MaxRPM are the key's admission limits; only an
		// administrator may state them.
		MaxConcurrent *int `json:"max_concurrent"`
		MaxRPM        *int `json:"max_rpm"`
	}
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	var deadline *time.Time
	if len(req.ExpiresAt) != 0 && json.Unmarshal(req.ExpiresAt, &deadline) != nil {
		writeAPIKeyExpiryError(w)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeProductError(w, http.StatusBadRequest, ErrorAPIKeyNameRequired, "API key name is required", nil)
		return
	}
	if !validateName(w, req.Name) {
		return
	}
	scope, ok := req.scope(w)
	if !ok {
		return
	}
	var binding *store.APIKeyPriority
	if req.Priority != nil {
		if !a.requireTenantAdmin(w, r) {
			return
		}
		parsed, ok := apiKeyPriority(w, *req.Priority)
		if !ok {
			return
		}
		// Refuse an unknown class before the key exists; the store checks
		// again when it binds.
		table, err := a.d.Store.PriorityClassTable()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		for _, name := range []string{parsed.Class, parsed.Ceiling} {
			if _, known := table.ByName(name); name != "" && !known {
				writeProductError(w, http.StatusBadRequest, messages.ErrorPriorityClassInvalid, "no priority class "+name, map[string]any{"field": "priority", "class": name})
				return
			}
		}
		// A ceiling below the key's own class (the default's when it binds
		// none) is refused before the key exists, as the store refuses it.
		own := table.Default
		if c, ok := table.ByName(parsed.Class); ok {
			own = c
		}
		if c, ok := table.ByName(parsed.Ceiling); ok && store.PriorityPolicyTakesCeiling(parsed.Policy) && c.Value < own.Value {
			writeProductError(w, http.StatusBadRequest, messages.ErrorPriorityClassInvalid, "the ceiling is below the key's class", map[string]any{"field": "priority", "class": parsed.Ceiling})
			return
		}
		binding = &parsed
	}
	var admissionMc, admissionRpm int
	if req.MaxConcurrent != nil || req.MaxRPM != nil {
		if !a.requireTenantAdmin(w, r) {
			return
		}
		if req.MaxConcurrent != nil {
			admissionMc = *req.MaxConcurrent
		}
		if req.MaxRPM != nil {
			admissionRpm = *req.MaxRPM
		}
		if admissionMc < 0 || admissionRpm < 0 {
			writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid,
				"rate limit values must be non-negative", map[string]any{"detail": "values must be >= 0"})
			return
		}
	}
	claims, _ := a.claimsFromRequest(r)
	if claims.TenantID == 0 {
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before managing API keys", nil)
		return
	}
	full, err := a.d.Store.CreateScopedAPIKeyWithExpiryForTenant(req.Name, claims.UserID, claims.TenantID, scope, deadline)
	if err != nil {
		writeAPIKeyScopeError(w, err)
		return
	}
	if admissionMc != 0 || admissionRpm != 0 {
		if err := a.d.Store.SetAPIKeyAdmission(auth.PrefixOf(full), admissionMc, admissionRpm); err != nil {
			// The key exists but runs unlimited: revoke it rather than hand
			// out a key with limits other than the ones asked for.
			_ = a.d.Store.RevokeAPIKey(auth.PrefixOf(full))
			writeAPIKeyScopeError(w, err)
			return
		}
	}
	if binding != nil {
		if err := a.d.Store.SetAPIKeyPriority(auth.PrefixOf(full), *binding); err != nil {
			// The key exists but runs unbound: revoke it rather than hand
			// out a key with a priority other than the one asked for.
			_ = a.d.Store.RevokeAPIKey(auth.PrefixOf(full))
			writeAPIKeyPriorityError(w, err)
			return
		}
	}
	// The full key is returned exactly once.
	writeJSON(w, http.StatusCreated, map[string]string{"name": req.Name, "key": full})
}

// setAPIKeyScope replaces which deployments a live key may call; the
// gateway applies it from the key's next request.
func (a *apiHandlers) setAPIKeyScope(w http.ResponseWriter, r *http.Request) {
	var req apiKeyScopeRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.AllDeployments == nil {
		writeProductError(w, http.StatusBadRequest, ErrorAPIKeyScopeInvalid, "all_deployments is required", nil)
		return
	}
	scope, ok := req.scope(w)
	if !ok {
		return
	}
	prefix := chi.URLParam(r, "prefix")
	if !a.requireAPIKeyOwner(w, r, prefix) {
		return
	}
	claims, _ := a.claimsFromRequest(r)
	if err := a.d.Store.SetAPIKeyScopeForTenant(prefix, claims.TenantID, scope); err != nil {
		writeAPIKeyScopeError(w, err)
		return
	}
	keys, err := a.apiKeyDTOs(r, time.Now().UTC())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	for _, k := range keys {
		if k.Prefix == prefix {
			writeJSON(w, http.StatusOK, k)
			return
		}
	}
	writeAPIKeyScopeError(w, store.ErrNotFound)
}

func (a *apiHandlers) deleteAPIKey(w http.ResponseWriter, r *http.Request) {
	prefix := chi.URLParam(r, "prefix")
	if !a.requireAPIKeyOwner(w, r, prefix) {
		return
	}
	if err := a.d.Store.RevokeAPIKey(prefix); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeProductError(w, http.StatusNotFound, ErrorAPIKeyNotFound, "no API key has this prefix", nil)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

func (a *apiHandlers) renewAPIKey(w http.ResponseWriter, r *http.Request) {
	prefix := chi.URLParam(r, "prefix")
	if !a.requireAPIKeyOwner(w, r, prefix) {
		return
	}
	var req struct {
		ExpiresAt      json.RawMessage `json:"expires_at"`
		ConfirmExpired bool            `json:"confirm_expired"`
	}
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	var deadline *time.Time
	if json.Unmarshal(req.ExpiresAt, &deadline) != nil || deadline == nil {
		writeAPIKeyExpiryError(w)
		return
	}
	switch err := a.d.Store.RenewAPIKey(prefix, *deadline, req.ConfirmExpired); {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, store.ErrAPIKeyExpiryState):
		writeProductError(w, http.StatusConflict, ErrorAPIKeyExpiryState,
			"the key cannot be renewed in its current state; refresh the key list", nil)
	default:
		writeAPIKeyScopeError(w, err)
	}
}

// setAPIKeySuspension pauses or resumes new /v1 authentication for a key.
func (a *apiHandlers) setAPIKeySuspension(w http.ResponseWriter, r *http.Request) {
	prefix := chi.URLParam(r, "prefix")
	if !a.requireAPIKeyOwner(w, r, prefix) {
		return
	}
	var req struct {
		Suspended *bool `json:"suspended"`
	}
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	if req.Suspended == nil {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid,
			"suspended is required", map[string]any{"field": "suspended", "detail": "suspended is required"})
		return
	}
	switch err := a.d.Store.SetAPIKeySuspension(prefix, *req.Suspended); {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, store.ErrAPIKeySuspensionState):
		writeProductError(w, http.StatusConflict, ErrorAPIKeySuspensionState,
			"the key cannot change suspension in its current state; refresh the key list", nil)
	default:
		writeAPIKeyScopeError(w, err)
	}
}

// requireAPIKeyOwner checks management access. Ownership never changes, so
// the following write transaction can safely recheck the key's state.
func (a *apiHandlers) requireAPIKeyOwner(w http.ResponseWriter, r *http.Request, prefix string) bool {
	claims, _ := a.claimsFromRequest(r)
	if claims.TenantID == 0 {
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before managing API keys", nil)
		return false
	}
	owner, tenant, err := a.d.Store.APIKeyOwnerTenant(prefix)
	if err == nil && tenant != claims.TenantID {
		err = store.ErrNotFound
	}
	if err == nil && !auth.TenantRoleAllows(claims.TenantRole, auth.TenantRoleAdmin) && (owner == 0 || owner != claims.UserID) {
		err = store.ErrNotFound
	}
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeProductError(w, http.StatusNotFound, ErrorAPIKeyNotFound, "no API key has this prefix", nil)
			return false
		}
		writeAPIKeyScopeError(w, err)
		return false
	}
	return true
}

const localTokenNoticePrefix = store.LocalTokenNoticePrefix

const tokenNoticeDay = 24 * time.Hour
const tokenNoticeWindow = 5 * tokenNoticeDay

func tokenIsExpiring(deadline *time.Time, now time.Time) bool {
	return deadline != nil && deadline.After(now) && deadline.Sub(now) < tokenNoticeWindow
}

func tokenMetadataVisible(r *http.Request) bool { return requestToken(r) == nil && !isAssistantRead(r) }

func tokenRemaining(deadline *time.Time, now time.Time) *int64 {
	if deadline == nil || !deadline.After(now) {
		return nil
	}
	seconds := int64(deadline.Sub(now) / time.Second)
	return &seconds
}

func (a *apiHandlers) tokenDeadlines(r *http.Request, now time.Time) ([]store.TokenDeadline, error) {
	claims, ok := a.claimsFromRequest(r)
	// Do not surface session-only platform token metadata through dashboard,
	// notices, or an assistant call made with a management API credential.
	if !ok || requestToken(r) != nil || isAssistantRead(r) {
		return nil, nil
	}
	return a.d.Store.UpcomingTokenDeadlines(claims.UserID, auth.TenantRoleAllows(claims.TenantRole, auth.TenantRoleAdmin), now, now.Add(tokenNoticeWindow))
}

func expiringToken(row store.TokenDeadline, now time.Time) dto.ExpiringToken {
	return dto.ExpiringToken{Kind: row.Kind, Name: row.Name, Prefix: row.Prefix,
		RemainingSeconds: int64(row.ExpiresAt.Sub(now) / time.Second)}
}

func (a *apiHandlers) overviewExpiringTokens(r *http.Request, now time.Time) ([]dto.ExpiringToken, error) {
	rows, err := a.tokenDeadlines(r, now)
	if err != nil {
		return nil, err
	}
	out := make([]dto.ExpiringToken, 0, len(rows))
	for _, row := range rows {
		if tokenIsExpiring(&row.ExpiresAt, now) {
			out = append(out, expiringToken(row, now))
		}
	}
	return out, nil
}

func tokenExpiryNotice(row store.TokenDeadline, now time.Time) dto.Notice {
	days := 5
	switch remaining := row.ExpiresAt.Sub(now); {
	case remaining <= tokenNoticeDay:
		days = 1
	case remaining <= 3*tokenNoticeDay:
		days = 3
	}
	// The deadline is part of the identity, so a changed deadline cannot
	// inherit the read mark from an earlier one. The prefix separates issuances.
	id := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%s:%s:%d", row.Kind, row.ID, row.Prefix, row.ExpiresAt.UTC().Format(time.RFC3339Nano), days)))
	published := row.ExpiresAt.UTC().Add(-time.Duration(days) * tokenNoticeDay)
	if row.CreatedAt.After(published) {
		published = row.CreatedAt.UTC()
	}
	return dto.Notice{
		ID: localTokenNoticePrefix + fmt.Sprintf("%x", id[:16]), Severity: "important", Kind: "token_expiry",
		PublishedAt: published, TokenExpiry: &dto.TokenExpiryNotice{ExpiringToken: expiringToken(row, now), ThresholdDays: days},
	}
}

func appendTokenNotices(list *dto.NoticeList, rows []store.TokenDeadline, read map[string]bool, now time.Time) {
	for _, row := range rows {
		n := tokenExpiryNotice(row, now)
		n.Read = read[n.ID]
		if !n.Read {
			list.Unread++
		}
		list.Notices = append(list.Notices, n)
	}
	rank := map[string]int{"critical": 0, "important": 1, "info": 2}
	sort.SliceStable(list.Notices, func(i, j int) bool {
		a, b := list.Notices[i], list.Notices[j]
		if rank[a.Severity] != rank[b.Severity] {
			return rank[a.Severity] < rank[b.Severity]
		}
		return a.PublishedAt.After(b.PublishedAt)
	})
}

func (a *apiHandlers) markTokenNoticesRead(r *http.Request, userID uint, ids []string, now time.Time) error {
	rows, err := a.tokenDeadlines(r, now)
	if err != nil {
		return err
	}
	current := make(map[string]bool, len(rows))
	for _, row := range rows {
		current[tokenExpiryNotice(row, now).ID] = true
	}
	valid := ids[:0]
	for _, id := range ids {
		if current[id] {
			valid = append(valid, id)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	if err := a.d.Store.PruneTokenNoticeReads(userID, now.Add(-tokenNoticeWindow)); err != nil {
		return err
	}
	return a.d.Store.MarkNoticesRead(userID, valid, now)
}

func (a *apiHandlers) setAPIKeyAdmission(w http.ResponseWriter, r *http.Request) {
	prefix := chi.URLParam(r, "prefix")
	// managementAdmin authenticates the caller and selects a tenant, but it
	// does not establish that the named key belongs to that tenant. Reuse the
	// same ownership check as scope, expiry and suspension so an administrator
	// cannot mutate another tenant's admission policy by guessing its prefix.
	if !a.requireAPIKeyOwner(w, r, prefix) {
		return
	}
	var req struct {
		MaxConcurrent *int `json:"max_concurrent"`
		MaxRPM        *int `json:"max_rpm"`
	}
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	if req.MaxConcurrent == nil || req.MaxRPM == nil {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid,
			"max_concurrent and max_rpm are required", map[string]any{"detail": "both fields are required"})
		return
	}
	if err := a.d.Store.SetAPIKeyAdmission(prefix, *req.MaxConcurrent, *req.MaxRPM); err != nil {
		switch {
		case errors.Is(err, store.ErrAPIKeyAdmissionInvalid):
			writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid,
				"rate limit values must be non-negative", map[string]any{"detail": "values must be >= 0"})
		case errors.Is(err, store.ErrNotFound):
			writeProductError(w, http.StatusNotFound, ErrorAPIKeyNotFound, "no such API key", nil)
		default:
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
