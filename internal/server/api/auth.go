package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/deployment"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/usagereport"

	"github.com/go-chi/chi/v5/middleware"
)

const managementCookie = "aiseed_session"

// sessionCookie is the management session cookie's name (SessionPolicy.Cookie).
func (a *apiHandlers) sessionCookie() string {
	if a.sessionPolicy.Cookie != "" {
		return a.sessionPolicy.Cookie
	}
	return managementCookie
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Tenant   string `json:"tenant,omitempty"`
}

func (a *apiHandlers) login(w http.ResponseWriter, r *http.Request) {
	if !a.managementOriginAllowed(r) {
		writeProductError(w, http.StatusForbidden, ErrorManagementOriginRejected, "cross-origin management request rejected", nil)
		return
	}
	if a.d.AuthSigner == nil || a.d.Store == nil {
		writeProductError(w, http.StatusServiceUnavailable, ErrorAuthNotConfigured, "management auth is not configured", nil)
		return
	}
	var req loginRequest
	if !decodeJSONBody(w, r, &req) || !validateTextField(w, "username", req.Username, deployment.MaxNameRunes) ||
		!validateTextField(w, "tenant", req.Tenant, deployment.MaxNameRunes) {
		return
	}
	username := strings.TrimSpace(req.Username)
	tenantSlug := strings.ToLower(strings.TrimSpace(req.Tenant))
	throttleIdentity := username
	if tenantSlug != "" {
		throttleIdentity = tenantSlug + "\x00" + username
	}
	finish, wait := a.loginThrottle.begin(time.Now().UTC(), a.loginClientIP(r), throttleIdentity)
	if wait > 0 {
		loginThrottled(w, wait)
		return
	}
	var u *store.User
	var err error
	if tenantSlug == "" {
		u, err = a.d.Store.AuthenticateUser(username, req.Password)
	} else {
		u, err = a.d.Store.AuthenticateTenantLocalUser(tenantSlug, username, req.Password)
	}
	finish(err == nil, time.Now().UTC())
	if errors.Is(err, store.ErrNotFound) {
		a.usageCounters().Inc(usagereport.KindLogin, "failed")
		writeProductError(w, http.StatusUnauthorized, ErrorInvalidCredentials, "invalid username or password", nil)
		return
	}
	if err != nil {
		a.writeManagementAuthError(w, err)
		return
	}
	policy := a.sessionPolicy.Normalized()
	credential, session, err := a.d.Store.CreateManagementSession(u, policy.IdleTimeout, policy.MaxLifetime)
	if err != nil {
		a.writeManagementAuthError(w, err)
		return
	}
	// Preserve the Bearer response for non-browser clients, bound to the same
	// revocable session. The browser receives only an opaque cookie.
	claims := auth.Claims{UserID: u.ID, Username: u.Username, Role: u.Role, TenantID: session.ActiveTenantID, MembershipVersion: session.MembershipVersion, SessionID: session.TokenHash}
	if session.ActiveTenantID != 0 {
		if membership, membershipErr := a.d.Store.TenantMembershipForUser(u.ID, session.ActiveTenantID); membershipErr == nil {
			claims.TenantRole = membership.Role
		}
	}
	token, err := a.d.AuthSigner.Sign(claims)
	if err != nil {
		_ = a.d.Store.DeleteManagementSession(session.TokenHash)
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	a.setManagementCookie(w, r, credential, session.AbsoluteExpiresAt)
	a.usageCounters().Inc(usagereport.KindLogin, "ok")
	w.Header().Set("Cache-Control", "no-store")
	// Keep the established login wire contract stable. Clients that understand
	// tenant context call /auth/tenants and /auth/tenant/switch explicitly.
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "user": map[string]any{
		"id": u.ID, "username": u.Username, "role": u.Role,
	}})
}

func (a *apiHandlers) logout(w http.ResponseWriter, r *http.Request) {
	if !a.managementOriginAllowed(r) {
		writeProductError(w, http.StatusForbidden, ErrorManagementOriginRejected, "cross-origin management request rejected", nil)
		return
	}
	if a.d.Store == nil {
		writeProductError(w, http.StatusServiceUnavailable, ErrorAuthNotConfigured, "management auth is not configured", nil)
		return
	}
	// Revoke every presented credential, even if a stale Authorization header
	// would otherwise hide the browser cookie under normal Bearer precedence.
	hashes := []string{}
	if cookie, err := r.Cookie(a.sessionCookie()); err == nil && len(cookie.Value) == 64 {
		hashes = append(hashes, store.HashToken(cookie.Value))
	}
	if hash, err := a.managementSessionHash(r); err == nil && (len(hashes) == 0 || hashes[0] != hash) {
		hashes = append(hashes, hash)
	}
	for _, hash := range hashes {
		if a.d.Store == nil {
			break
		}
		if err := a.d.Store.DeleteManagementSession(hash); err != nil {
			writeErr(w, http.StatusServiceUnavailable, err)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{Name: a.sessionCookie(), Value: "", Path: "/", HttpOnly: true, MaxAge: -1, SameSite: http.SameSiteLaxMode, Secure: a.managementCookieSecure(r)})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

func (a *apiHandlers) me(w http.ResponseWriter, r *http.Request) {
	id, err := a.authenticateIdentity(r)
	if err != nil {
		a.writeManagementAuthError(w, err)
		return
	}
	claims := id.claims
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"id": claims.UserID, "username": claims.Username, "role": claims.Role, "local_admin": claims.LocalAdmin, "password_policy": passwordPolicy()})
}

// activity reports browser interaction. Passive GET polling and connection
// keepalives do not extend inactivity deadlines.
func (a *apiHandlers) activity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (a *apiHandlers) managementSessionHash(r *http.Request) (string, error) {
	if bearer := auth.BearerToken(r.Header.Get("Authorization")); bearer != "" {
		if a.d.AuthSigner == nil {
			return "", auth.ErrInvalidToken
		}
		claims, err := a.d.AuthSigner.Verify(bearer)
		if err != nil {
			return "", err
		}
		if claims.SessionID == "" {
			return "", auth.ErrInvalidToken
		}
		return claims.SessionID, nil
	}
	cookie, err := r.Cookie(a.sessionCookie())
	if err != nil || cookie.Value == "" || len(cookie.Value) != 64 {
		return "", auth.ErrInvalidToken
	}
	return store.HashToken(cookie.Value), nil
}

func (a *apiHandlers) authenticateManagement(r *http.Request) (auth.Claims, *store.ManagementSession, error) {
	if a.d.Store == nil {
		return auth.Claims{}, nil, auth.ErrInvalidToken
	}
	hash, err := a.managementSessionHash(r)
	if err != nil {
		return auth.Claims{}, nil, err
	}
	u, session, err := a.d.Store.ManagementSessionByHash(hash)
	if err != nil {
		return auth.Claims{}, nil, err
	}
	if bearer := auth.BearerToken(r.Header.Get("Authorization")); bearer != "" {
		claims, err := a.d.AuthSigner.Verify(bearer)
		if err != nil {
			return auth.Claims{}, nil, err
		}
		if claims.UserID != u.ID {
			return auth.Claims{}, nil, auth.ErrInvalidToken
		}
		if claims.TenantID != session.ActiveTenantID || claims.MembershipVersion != session.MembershipVersion {
			return auth.Claims{}, nil, auth.ErrInvalidToken
		}
	}
	claims := auth.Claims{UserID: u.ID, Username: u.Username, Role: u.Role, TenantID: session.ActiveTenantID, MembershipVersion: session.MembershipVersion, SessionID: hash, LocalAdmin: u.LocalAdmin && u.Role == "admin"}
	if session.ActiveTenantID != 0 {
		membership, err := a.d.Store.TenantMembershipForUser(u.ID, session.ActiveTenantID)
		if err != nil {
			return auth.Claims{}, nil, err
		}
		if membership.Version != session.MembershipVersion {
			return auth.Claims{}, nil, store.ErrTenantMembershipInactive
		}
		claims.TenantRole = membership.Role
	}
	return claims, session, nil
}

func (a *apiHandlers) claimsFromRequest(r *http.Request) (auth.Claims, bool) {
	if id, ok := r.Context().Value(identityKey{}).(identity); ok {
		return id.claims, true
	}
	id, err := a.authenticateIdentity(r)
	return id.claims, err == nil
}

func (a *apiHandlers) managementStreamAllowed(r *http.Request, admin bool) bool {
	id, err := a.authenticateIdentity(r)
	if err != nil || id.claims.TenantID == 0 || (admin && id.claims.Role != "admin") {
		return false
	}
	// A platform token can remain valid across a role change. Its old stream
	// must not continue with the permissions captured at connection time.
	p, ok := auth.PrincipalFromContext(r.Context())
	return ok && p.TenantID == id.claims.TenantID && p.UserID == id.claims.UserID && p.MembershipVersion == id.claims.MembershipVersion
}

func (a *apiHandlers) writeManagementAuthError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrTenantMembershipRequired) {
		writeProductError(w, http.StatusForbidden, ErrorTenantMembershipRequired, "tenant membership required", nil)
		return
	}
	if errors.Is(err, store.ErrTenantContextRequired) {
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before using this resource", nil)
		return
	}
	if errors.Is(err, store.ErrTenantMembershipInactive) {
		writeProductError(w, http.StatusForbidden, ErrorTenantMembershipInactive, "tenant membership is inactive", nil)
		return
	}
	if errors.Is(err, store.ErrTenantSuspended) {
		writeProductError(w, http.StatusForbidden, ErrorTenantSuspended, "tenant is suspended", nil)
		return
	}
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, auth.ErrInvalidToken) || errors.Is(err, auth.ErrExpiredToken) {
		writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "authentication required", nil)
		return
	}
	writeErr(w, http.StatusServiceUnavailable, err)
}

// tenantContext rejects business routes for a multi-tenant session that has
// not selected an active tenant. Authentication and tenant-switch routes stay
// outside this middleware so the user can recover by choosing one.
func (a *apiHandlers) tenantContext(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, ok := auth.PrincipalFromContext(r.Context())
		if !ok || principal.TenantID == 0 {
			writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before using this resource", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *apiHandlers) managementAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := a.authenticateIdentity(r)
		if err != nil {
			a.writeManagementAuthError(w, err)
			return
		}
		if !managementTenantSelected(w, r, id) {
			return
		}
		if id.token == nil && r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if !a.managementOriginAllowed(r) {
				writeProductError(w, http.StatusForbidden, ErrorManagementOriginRejected, "cross-origin management request rejected", nil)
				return
			}
			if a.managementRenewDue(id.session) {
				session, err := a.d.Store.RenewManagementSession(id.claims.SessionID, a.sessionPolicy.Normalized().IdleTimeout)
				if err != nil {
					a.writeManagementAuthError(w, err)
					return
				}
				if auth.BearerToken(r.Header.Get("Authorization")) == "" {
					cookie, _ := r.Cookie(a.sessionCookie())
					a.setManagementCookie(w, r, cookie.Value, session.AbsoluteExpiresAt)
				}
			}
		}
		principal := auth.Principal{UserID: id.claims.UserID, Username: id.claims.Username, TenantID: id.claims.TenantID, MembershipVersion: id.claims.MembershipVersion, Role: id.claims.Role, TenantRole: id.claims.TenantRole, RequestID: middleware.GetReqID(r.Context())}
		if id.token != nil {
			principal.CredentialKind = "platform_token"
		} else {
			principal.CredentialKind = "management_session"
		}
		ctx := context.WithValue(r.Context(), identityKey{}, id)
		ctx = auth.WithPrincipal(ctx, principal)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// managementRenewInterval is how often a login session's idle deadline is
// rewritten. Every mutation used to renew: a console that saves a form, edits
// a template and polls a stream became a burst of writes on the
// single-connection pool, each re-sending a cookie whose expiry did not move
// (the cookie carries the absolute deadline, not the idle one).
const managementRenewInterval = time.Minute

// managementRenewDue reports whether the idle deadline needs rewriting for
// this request. The deadline only has to outlive the idle timeout, so a
// session renewed less than managementRenewInterval ago already will.
func (a *apiHandlers) managementRenewDue(session *store.ManagementSession) bool {
	idle := a.sessionPolicy.Normalized().IdleTimeout
	// A clamp at the absolute lifetime cannot be extended again, and a short
	// idle timeout leaves no room for the interval: renew both as before.
	if idle <= 2*managementRenewInterval {
		return true
	}
	if session == nil || !session.ExpiresAt.Before(session.AbsoluteExpiresAt) {
		return false
	}
	return session.ExpiresAt.Sub(time.Now().UTC()) < idle-managementRenewInterval
}

func (a *apiHandlers) managementAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.requireManagementAdmin(w, r) {
			next.ServeHTTP(w, r)
		}
	})
}

// tenantRole requires a role in the active tenant. Platform account roles do
// not bypass this check: platform-wide operations must use their explicit
// platform route, while tenant operations require the membership role.
func (a *apiHandlers) tenantRole(required string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			principal, ok := auth.PrincipalFromContext(r.Context())
			if !ok || principal.TenantID == 0 {
				writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before using this resource", nil)
				return
			}
			if !tokenAllowsImpact(requestToken(r), r.Method, resolveRequestPattern(r)) {
				writeProductError(w, http.StatusForbidden, ErrorPlatformTokenReadOnly, "token scope does not permit this operation", nil)
				return
			}
			if !auth.TenantRoleAllows(principal.TenantRole, required) {
				writeProductError(w, http.StatusForbidden, ErrorTenantRoleRequired, "tenant role does not permit this operation", map[string]any{"required_role": required})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// requireTenantAdmin guards tenant-owned credentials and other tenant
// administration actions. Platform account roles do not bypass this check;
// cross-tenant/platform operations use their explicit platform routes.
func (a *apiHandlers) requireTenantAdmin(w http.ResponseWriter, r *http.Request) bool {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok || principal.TenantID == 0 {
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before using this resource", nil)
		return false
	}
	if !tokenAllowsImpact(requestToken(r), r.Method, resolveRequestPattern(r)) {
		writeProductError(w, http.StatusForbidden, ErrorPlatformTokenReadOnly, "token scope does not permit this operation", nil)
		return false
	}
	if !auth.TenantRoleAllows(principal.TenantRole, auth.TenantRoleAdmin) {
		writeProductError(w, http.StatusForbidden, ErrorTenantRoleRequired, "tenant administrator role required", map[string]any{"required_role": auth.TenantRoleAdmin})
		return false
	}
	return true
}

func (a *apiHandlers) requireManagementAdmin(w http.ResponseWriter, r *http.Request) bool {
	id, err := a.authenticateIdentity(r)
	if err != nil {
		a.writeManagementAuthError(w, err)
		return false
	}
	if !managementTenantSelected(w, r, id) {
		return false
	}
	if !tokenAllowsImpact(id.token, r.Method, resolveRequestPattern(r)) {
		writeProductError(w, http.StatusForbidden, ErrorPlatformTokenReadOnly, "token scope does not permit this operation", nil)
		return false
	}
	if id.claims.Role != "admin" {
		writeProductError(w, http.StatusForbidden, ErrorAdministratorRequired, "administrator role required", nil)
		return false
	}
	return true
}

func (a *apiHandlers) managementOriginAllowed(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	} // Non-browser clients do not send Origin.
	u, err := url.Parse(origin)
	base, baseErr := url.Parse(a.managementRequestOrigin(r))
	return err == nil && baseErr == nil && u.Scheme == base.Scheme && strings.EqualFold(u.Host, base.Host) &&
		u.User == nil && u.RawQuery == "" && u.Fragment == "" && (u.Path == "" || u.Path == "/")
}

func (a *apiHandlers) managementCookieSecure(r *http.Request) bool {
	base, err := url.Parse(a.managementRequestOrigin(r))
	return r.TLS != nil || (err == nil && base.Scheme == "https")
}

func (a *apiHandlers) setManagementCookie(w http.ResponseWriter, r *http.Request, value string, expires time.Time) {
	maxAge := int(time.Until(expires).Seconds())
	if maxAge <= 0 {
		maxAge = -1
	}
	http.SetCookie(w, &http.Cookie{Name: a.sessionCookie(), Value: value, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: a.managementCookieSecure(r), Expires: expires, MaxAge: maxAge})
}

// identity is who a management request acts as, resolved once by
// managementAuth: a login session, or a platform token and its user.
type identity struct {
	claims auth.Claims
	token  *store.PlatformToken
	// session is the login session this request was authenticated with (nil
	// for a platform token). managementAuth reads its idle deadline to decide
	// whether a renewal is due.
	session *store.ManagementSession
}

type identityKey struct{}

// requestToken is the platform token a request authenticated with, or nil
// for a login session.
func requestToken(r *http.Request) *store.PlatformToken {
	id, _ := r.Context().Value(identityKey{}).(identity)
	return id.token
}

// authenticateIdentity revalidates login sessions and uses the platform-token
// verifier, including on streams where a request's identity can be stale.
func (a *apiHandlers) authenticateIdentity(r *http.Request) (identity, error) {
	if bearer := auth.BearerToken(r.Header.Get("Authorization")); auth.IsPlatformToken(bearer) {
		if a.d.Store == nil {
			return identity{}, auth.ErrInvalidToken
		}
		token, user, err := a.d.Store.CheckPlatformToken(bearer)
		if errors.Is(err, store.ErrInvalidPlatformToken) {
			return identity{}, auth.ErrInvalidToken
		}
		if err != nil {
			return identity{}, err
		}
		claims := auth.Claims{UserID: user.ID, Username: user.Username, Role: user.Role, TenantID: token.TenantID}
		if token.TenantID != 0 {
			membership, membershipErr := a.d.Store.TenantMembershipForUser(user.ID, token.TenantID)
			if membershipErr != nil {
				return identity{}, membershipErr
			}
			claims.TenantRole = membership.Role
			claims.MembershipVersion = membership.Version
		}
		return identity{claims: claims, token: token}, nil
	}
	claims, session, err := a.authenticateManagement(r)
	return identity{claims: claims, session: session}, err
}

// sessionOnly refuses platform tokens: what it guards is managed from a
// login session.
func sessionOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if t := requestToken(r); t != nil {
			writeProductError(w, http.StatusForbidden, ErrorPlatformTokenNotAllowed, "platform tokens are managed from a login session", map[string]any{"scope": t.Scope})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// canRequestAdminWrite projects the current management identity onto resource
// action DTOs. Mutation routes still revalidate the identity at execution.
func canRequestAdminWrite(r *http.Request) bool {
	id, ok := r.Context().Value(identityKey{}).(identity)
	return ok && id.claims.Role == "admin" && tokenAllowsWrite(id.token) && !isAssistantRead(r)
}

func tokenAllowsWrite(t *store.PlatformToken) bool {
	return t == nil || t.Scope == store.PlatformTokenWrite || t.Scope == store.PlatformTokenReversibleWrite || t.Scope == store.PlatformTokenAllWrite
}

// readTokensRead lets a read token only read: GET, HEAD and OPTIONS.
func readTokensRead(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if t := requestToken(r); !tokenAllowsImpact(t, r.Method, resolveRequestPattern(r)) {
			writeProductError(w, http.StatusForbidden, ErrorPlatformTokenReadOnly, "a read token can only read", map[string]any{"scope": t.Scope})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withClaims hands the signed-in user's claims to next through the request
// context, so the playground's request records name the user.
func (a *apiHandlers) withClaims(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if claims, ok := a.claimsFromRequest(r); ok {
			r = r.WithContext(auth.WithClaims(r.Context(), claims))
		}
		next.ServeHTTP(w, r)
	})
}

// managementRequestOrigin trusts forwarded origin headers only from a
// trusted proxy peer, keeping cookie security and Origin checks aligned.
func (a *apiHandlers) managementRequestOrigin(r *http.Request) string {
	scheme, host := "http", r.Host
	if r.TLS != nil {
		scheme = "https"
	}
	if a.sessionPolicy.Proxies.Peer(r) {
		if strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		if forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); forwarded != "" {
			host = forwarded
		}
		host = withForwardedPort(host, scheme, r.Header.Get("X-Forwarded-Port"))
	}
	return scheme + "://" + host
}

// withForwardedPort restores the port a proxy dropped from the host: nginx's
// $host carries no port, so behind "listen 8808" the browser's Origin has
// :8808 while the forwarded host does not. A host that names a port keeps it,
// and the scheme's default port is left implicit, as browsers write Origin.
func withForwardedPort(host, scheme, forwardedPort string) string {
	port, err := strconv.Atoi(strings.TrimSpace(forwardedPort))
	if err != nil || port < 1 || port > 65535 || host == "" {
		return host
	}
	if _, _, err := net.SplitHostPort(host); err == nil {
		return host
	}
	if (scheme == "https" && port == 443) || (scheme == "http" && port == 80) {
		return host
	}
	return net.JoinHostPort(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"), strconv.Itoa(port))
}
