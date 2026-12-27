package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/store"
)

// Platform API tokens authenticate the management API and MCP as the user
// who made them (auth.go). Each user manages their own, from a login
// session only.

func platformTokenDTO(t store.PlatformToken) dto.PlatformToken {
	return dto.PlatformToken{ID: t.ID, Name: t.Name, Prefix: t.Prefix, Scope: t.Scope, CreatedAt: t.CreatedAt.UTC(), ExpiresAt: utcTimePtr(t.ExpiresAt), LastUsedAt: utcTimePtr(t.LastUsedAt)}
}

func (a *apiHandlers) listPlatformTokens(w http.ResponseWriter, r *http.Request) {
	expiry, err := listValues(r, "expiry", []string{"expiring"})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	claims, _ := a.claimsFromRequest(r)
	rows, err := a.d.Store.ListPlatformTokensForTenant(claims.UserID, claims.TenantID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	items := make([]dto.PlatformToken, 0, len(rows))
	now := time.Now().UTC()
	minimum, maximum := store.TokenExpiryBounds(now)
	for _, row := range rows {
		if expiry["expiring"] && !tokenIsExpiring(row.ExpiresAt, now) {
			continue
		}
		item := platformTokenDTO(row)
		item.RemainingSeconds = tokenRemaining(row.ExpiresAt, now)
		item.Expired = row.ExpiresAt != nil && item.RemainingSeconds == nil
		if minimum, ok := row.RenewalMinimum(now); ok {
			if minimum.Before(maximum) {
				item.RenewExpiry = &dto.PlatformTokenRenewExpiry{
					TokenExpiryPolicy:    dto.TokenExpiryPolicy{MinExclusive: minimum, MaxInclusive: maximum},
					RequiresConfirmation: row.ExpiredAt(now),
				}
			}
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, dto.PlatformTokenList{List: dto.NewList(items), Scopes: []string{store.PlatformTokenRead, store.PlatformTokenReversibleWrite, store.PlatformTokenAllWrite},
		ExpiryPolicy: dto.TokenExpiryPolicy{MinExclusive: minimum, MaxInclusive: maximum},
	})
}

func (a *apiHandlers) renewPlatformToken(w http.ResponseWriter, r *http.Request) {
	claims, _ := a.claimsFromRequest(r)
	id, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, strconv.IntSize)
	if err != nil {
		writeProductError(w, http.StatusBadRequest, ErrorPlatformTokenIDInvalid, "invalid token id", nil)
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
		writeProductError(w, http.StatusBadRequest, ErrorPlatformTokenExpiryInvalid,
			"expires_at must be an RFC3339 timestamp in the allowed future range", map[string]any{"max": store.MaxTokenExpiryDays})
		return
	}
	switch err := a.d.Store.RenewPlatformTokenForTenant(claims.UserID, claims.TenantID, uint(id), *deadline, req.ConfirmExpired); {
	case err == nil:
		if a.d.Log != nil {
			a.d.Log.Info("platform token renewed", "user", claims.Username, "token_id", id, "expires_at", deadline.UTC(), "restored", req.ConfirmExpired)
		}
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, store.ErrPlatformTokenExpiryInvalid):
		writeProductError(w, http.StatusBadRequest, ErrorPlatformTokenExpiryInvalid,
			"expires_at must be an RFC3339 timestamp in the allowed future range", map[string]any{"max": store.MaxTokenExpiryDays})
	case errors.Is(err, store.ErrPlatformTokenExpiryState):
		writeProductError(w, http.StatusConflict, ErrorPlatformTokenExpiryState,
			"the platform token cannot be renewed in its current state; refresh the token list", nil)
	case errors.Is(err, store.ErrNotFound):
		writeProductError(w, http.StatusNotFound, ErrorPlatformTokenIDInvalid, "no platform token has this id", nil)
	default:
		writeErr(w, http.StatusInternalServerError, err)
	}
}

func (a *apiHandlers) createPlatformToken(w http.ResponseWriter, r *http.Request) {
	claims, _ := a.claimsFromRequest(r)
	var req dto.PlatformTokenRequest
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	if !validateName(w, req.Name) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 128 {
		writeProductError(w, http.StatusBadRequest, ErrorPlatformTokenNameInvalid, "name must be 1 to 128 UTF-8 bytes after trimming", map[string]any{"max": 128})
		return
	}
	if req.Scope == "" {
		req.Scope = store.PlatformTokenRead
	}
	if !store.ValidPlatformTokenScope(req.Scope) {
		writeProductError(w, http.StatusBadRequest, ErrorPlatformTokenScopeInvalid, "unknown platform token scope", map[string]any{"scope": req.Scope})
		return
	}
	expires, ok := platformTokenExpiry(w, req, time.Now().UTC())
	if !ok {
		return
	}
	full, row, err := a.d.Store.CreatePlatformTokenForTenant(claims.UserID, claims.TenantID, req.Name, req.Scope, expires)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if a.d.Log != nil {
		a.d.Log.Info("platform token created", "user", claims.Username, "prefix", row.Prefix, "scope", row.Scope, "expires_at", expires)
	}
	writeJSON(w, http.StatusCreated, dto.PlatformTokenCreated{Token: full, Item: platformTokenDTO(*row)})
}

func platformTokenExpiry(w http.ResponseWriter, req dto.PlatformTokenRequest, now time.Time) (*time.Time, bool) {
	invalid := func(detail string) (*time.Time, bool) {
		writeProductError(w, http.StatusBadRequest, ErrorPlatformTokenExpiryInvalid, detail, map[string]any{"max": store.MaxTokenExpiryDays})
		return nil, false
	}
	if len(req.ExpiresAt) != 0 {
		if len(req.ExpiresInDays) != 0 {
			return invalid("expires_at and expires_in_days are mutually exclusive")
		}
		minimum, maximum := store.TokenExpiryBounds(now)
		var deadline *time.Time
		if json.Unmarshal(req.ExpiresAt, &deadline) != nil ||
			(deadline != nil && (!deadline.After(minimum) || deadline.After(maximum))) {
			return invalid("expires_at must be an RFC3339 timestamp in the allowed future range")
		}
		return utcTimePtr(deadline), true
	}
	var days int
	if len(req.ExpiresInDays) != 0 {
		if err := json.Unmarshal(req.ExpiresInDays, &days); err != nil {
			writeJSONBodyError(w, err)
			return nil, false
		}
	}
	if days < 0 || days > store.MaxTokenExpiryDays {
		return invalid("expires_in_days must be 0 (never) to " + strconv.Itoa(store.MaxTokenExpiryDays))
	}
	if days == 0 {
		return nil, true
	}
	deadline := now.AddDate(0, 0, days)
	return &deadline, true
}

func (a *apiHandlers) deletePlatformToken(w http.ResponseWriter, r *http.Request) {
	claims, _ := a.claimsFromRequest(r)
	id, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeProductError(w, http.StatusBadRequest, ErrorPlatformTokenIDInvalid, "invalid token id", nil)
		return
	}
	row, err := a.d.Store.DeletePlatformTokenForTenant(claims.UserID, claims.TenantID, uint(id))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if a.d.Log != nil {
		a.d.Log.Info("platform token revoked", "user", claims.Username, "prefix", row.Prefix, "scope", row.Scope)
	}
	w.WriteHeader(http.StatusNoContent)
}
