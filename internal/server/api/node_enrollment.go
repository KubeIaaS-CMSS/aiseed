package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/provision"
)

// getNodeEnrollment reports the token's status without revealing it.
func (a *apiHandlers) getNodeEnrollment(w http.ResponseWriter, _ *http.Request) {
	status, err := a.d.Store.NodeEnrollmentStatus()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.NodeEnrollmentStatus{
		Enabled: status.Enabled, TokenPrefix: status.TokenPrefix, CreatedAt: status.CreatedAt,
	})
}

// rotateNodeEnrollment creates or replaces the shared enrollment token. The
// token and its install command are returned once; later reads see only the
// prefix. Nodes already enrolled keep their own node tokens.
func (a *apiHandlers) rotateNodeEnrollment(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ServerURL string `json:"server_url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	serverURL, err := normalizeInstallServerURL(req.ServerURL)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	token, status, err := a.d.Store.RotateNodeEnrollment()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// Rotating replaces the credential every new node must show; an audit
	// trail with the operator's address is the record of who let new hosts
	// in. The token itself is not logged.
	if a.d.Log != nil {
		a.d.Log.Info("node enrollment token rotated", "peer", a.loginClientIP(r), "token_prefix", status.TokenPrefix)
	}
	writeJSON(w, http.StatusOK, dto.NodeEnrollmentToken{
		Enabled:        status.Enabled,
		TokenPrefix:    status.TokenPrefix,
		CreatedAt:      status.CreatedAt,
		Token:          token,
		InstallCommand: provision.EnrollmentInstallCommand(serverURL, token),
	})
}

// revokeNodeEnrollment stops new nodes from using the shared token.
func (a *apiHandlers) revokeNodeEnrollment(w http.ResponseWriter, r *http.Request) {
	if err := a.d.Store.RevokeNodeEnrollment(); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if a.d.Log != nil {
		a.d.Log.Info("node enrollment token revoked", "peer", a.loginClientIP(r))
	}
	writeJSON(w, http.StatusOK, dto.NodeEnrollmentStatus{Enabled: false})
}

// nodeEnroll is the agent-facing exchange: the shared token proves that the
// caller may create a node, and the caller's UUID decides which one. A UUID
// that already has a node is refused without a credential, so a leaked shared
// token cannot mint a node token for a node whose UUID is readable in the UI.
// Every outcome is logged with the peer, so a leaked token shows up as
// refused attempts from addresses that should not be enrolling hosts.
func (a *apiHandlers) nodeEnroll(w http.ResponseWriter, r *http.Request) {
	var req dto.NodeEnrollRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	serverURL, err := normalizeInstallServerURL(req.ServerURL)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	peer := a.loginClientIP(r)
	node, err := a.d.Store.EnrollNode(req.Token, req.NodeUUID, req.Name, serverURL, req.HostSystemUUID)
	if err != nil {
		if a.d.Log != nil {
			a.d.Log.Warn("node enrollment refused", "reason", nodeEnrollRefusalReason(err), "peer", peer, "uuid", strings.TrimSpace(req.NodeUUID), "err", err)
		}
		if writeNodeEnrollError(w, err) {
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if a.d.Log != nil {
		a.d.Log.Info("node enrolled with the shared token", "node", req.Name, "uuid", node.UUID, "peer", peer)
	}
	writeJSON(w, http.StatusOK, dto.NodeEnrollResponse{NodeUUID: node.UUID, NodeToken: node.Token})
}
