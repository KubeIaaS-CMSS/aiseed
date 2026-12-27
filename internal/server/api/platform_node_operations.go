package api

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/messages"
)

func (a *apiHandlers) verifiedPlatformNodeProof(r *http.Request, action, nodeUUID, token string) (auth.PlatformCapability, bool) {
	id, _ := r.Context().Value(identityKey{}).(identity)
	p, _ := requestPrincipal(r)
	if id.session == nil || !auth.IsPlatformAdmin(p.Role) || a.d.AuthSigner == nil {
		return auth.PlatformCapability{}, false
	}
	proof, err := a.d.AuthSigner.VerifyPlatformCapability(token)
	return proof, err == nil && proof.Action == action && proof.TargetNodeUUID == nodeUUID &&
		proof.ActorUserID == p.UserID && proof.ActorTenantID == p.TenantID &&
		proof.SessionID == id.session.TokenHash && proof.MembershipVersion == p.MembershipVersion
}

func platformNodePrincipal(ctx context.Context, action string) context.Context {
	p, _ := auth.PrincipalFromContext(ctx)
	p.CredentialKind = "platform_capability"
	p.Capabilities = []string{action}
	return auth.WithPrincipal(ctx, p)
}

func (a *apiHandlers) platformNodeMutation(action string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			uuid := chi.URLParam(r, "uuid")
			proof, ok := a.verifiedPlatformNodeProof(r, action, uuid, r.Header.Get("X-Aiseed-Platform-Capability"))
			if !ok {
				writeProductError(w, http.StatusForbidden, messages.ErrorForbidden, "an explicit platform node capability is required", nil)
				return
			}
			audit, ok := a.platformAuditFields(w, r, 0, proof.Reason)
			if !ok {
				return
			}
			r = r.WithContext(platformNodePrincipal(r.Context(), action))
			// Persist the authorized attempt before touching the node. A failed
			// audit write cannot turn into an unrecorded platform mutation.
			if err := a.appendPlatformAudit(r, audit, "platform."+action, "node", uuid, "REQUESTED", nil); err != nil {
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
			if err := a.appendPlatformAudit(r, audit, "platform."+action+".result", "node", uuid, code, map[string]any{"status": status}); err != nil && a.d.Log != nil {
				a.d.Log.Error("could not record platform node operation result", "action", action, "node", uuid, "request_id", audit.CorrelationID, "err", err)
			}
		})
	}
}
