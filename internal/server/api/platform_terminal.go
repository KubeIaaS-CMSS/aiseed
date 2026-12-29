package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/messages"
)

const hostTerminalProtocol = "aiseed.host-terminal.v1"

// Browsers cannot set an arbitrary WebSocket handshake header. Offer the
// session-bound proof as a protocol token and negotiate only the fixed
// protocol name; the proof never goes in the URL or response headers.
func (a *apiHandlers) platformHostTerminal(w http.ResponseWriter, r *http.Request) {
	var proofToken string
	var protocol bool
	for _, value := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, part := range strings.Split(value, ",") {
			name := strings.TrimSpace(part)
			if name == hostTerminalProtocol {
				protocol = true
			} else if strings.HasPrefix(name, "apc1.") {
				proofToken = name
			}
		}
	}
	uuid := chi.URLParam(r, "uuid")
	proof, ok := a.verifiedPlatformNodeProof(r, auth.PlatformHostTerminal, uuid, proofToken)
	if !protocol || !ok {
		a.appendPlatformAuditFailure(r, 0, "platform.host_terminal.denied", "node", uuid, "DENIED", map[string]any{"reason": "proof_invalid"})
		writeProductError(w, http.StatusForbidden, messages.ErrorForbidden, "an explicit host terminal capability is required", nil)
		return
	}
	audit, ok := a.platformAuditFields(w, r, 0, proof.Reason)
	if !ok {
		return
	}
	r = r.WithContext(platformNodePrincipal(r.Context(), auth.PlatformHostTerminal))
	ctx, cancel := context.WithDeadline(r.Context(), time.Unix(proof.ExpiresAt, 0))
	defer cancel()
	a.serveNodeTerminal(w, r.WithContext(ctx), proto.TermTargetHost, &audit)
}
