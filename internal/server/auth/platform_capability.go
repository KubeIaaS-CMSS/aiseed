package auth

import (
	"crypto/hmac"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

const (
	PlatformCapabilityLifetime  = 5 * time.Minute
	PlatformTenantCatalog       = "tenant.catalog.read"
	PlatformTenantCreate        = "tenant.create"
	PlatformTenantStatus        = "tenant.status.write"
	PlatformTenantAccountsRead  = "tenant.accounts.read"
	PlatformTenantAccountStatus = "tenant.accounts.status.write"
	PlatformTenantGrants        = "tenant.grants.write"
	PlatformTenantAudit         = "tenant.audit.read"
	PlatformPeerTransferRead    = "peer_transfer.read"
	PlatformHostTerminal        = "node.host_terminal.open"
	PlatformNodeEvict           = "node.evict"
	PlatformNodeUpgrade         = "node.upgrade"
	PlatformNodeRuntimeRestart  = "node.runtime.restart"
	PlatformNodeSSHWrite        = "node.ssh.write"
	PlatformNodeSSHDelete       = "node.ssh.delete"
	PlatformNodeTokenRegenerate = "node.token.regenerate"
	PlatformNodeRecovery        = "node.recovery.trigger"
	PlatformNodeCredentialsRead = "node.credentials.read"
	PlatformAgentUpgradeCreate  = "agent_upgrade.create"
	PlatformAgentUpgradeStop    = "agent_upgrade.stop"
	PlatformAgentUpgradeRelease = "agent_upgrade.release"
)

// PlatformCapability is an additional, short-lived proof for an explicit
// platform operation (ADR 0103). A live management session is still required;
// this proof cannot authenticate either a login or an ordinary tenant request.
type PlatformCapability struct {
	ActorUserID           uint   `json:"actor_user_id"`
	ActorTenantID         uint   `json:"actor_tenant_id"`
	SessionID             string `json:"session_id"`
	MembershipVersion     uint64 `json:"membership_version"`
	Action                string `json:"action"`
	TargetTenantID        uint   `json:"target_tenant_id"`
	TargetNodeUUID        string `json:"target_node_uuid,omitempty"`
	TargetUpgradeRunID    uint   `json:"target_upgrade_run_id,omitempty"`
	TargetUpgradeSnapshot string `json:"target_upgrade_snapshot,omitempty"`
	Reason                string `json:"reason"`
	IssuedAt              int64  `json:"issued_at"`
	ExpiresAt             int64  `json:"expires_at"`
}

func ValidPlatformCapabilityTarget(action string, tenantID uint) bool {
	switch action {
	case PlatformTenantCatalog, PlatformTenantCreate, PlatformPeerTransferRead:
		return tenantID == 0
	case PlatformTenantStatus, PlatformTenantAccountsRead, PlatformTenantAccountStatus, PlatformTenantGrants, PlatformTenantAudit:
		return tenantID != 0
	default:
		return false
	}
}

func validPlatformCapability(c PlatformCapability) bool {
	return c.ActorUserID != 0 && c.ActorTenantID != 0 && c.SessionID != "" && c.MembershipVersion != 0 &&
		c.ValidTarget() && strings.TrimSpace(c.Reason) != "" && len(c.Reason) <= 512 &&
		c.ExpiresAt > c.IssuedAt && c.ExpiresAt-c.IssuedAt <= int64(PlatformCapabilityLifetime/time.Second)
}

func (c PlatformCapability) ValidTarget() bool {
	nodeTarget := c.TargetNodeUUID != "" && len(c.TargetNodeUUID) <= 128 && strings.TrimSpace(c.TargetNodeUUID) == c.TargetNodeUUID
	switch c.Action {
	case PlatformAgentUpgradeCreate:
		snapshot, err := hex.DecodeString(c.TargetUpgradeSnapshot)
		return err == nil && len(snapshot) == 32 && c.TargetTenantID == 0 && c.TargetNodeUUID == "" && c.TargetUpgradeRunID == 0
	case PlatformAgentUpgradeStop, PlatformAgentUpgradeRelease:
		validNode := c.TargetNodeUUID == ""
		if c.Action == PlatformAgentUpgradeRelease {
			validNode = nodeTarget
		}
		return validNode && c.TargetTenantID == 0 && c.TargetUpgradeRunID != 0 && c.TargetUpgradeSnapshot == ""
	}
	if c.TargetUpgradeRunID != 0 || c.TargetUpgradeSnapshot != "" {
		return false
	}
	switch c.Action {
	case PlatformHostTerminal, PlatformNodeEvict, PlatformNodeUpgrade, PlatformNodeRuntimeRestart,
		PlatformNodeSSHWrite, PlatformNodeSSHDelete, PlatformNodeTokenRegenerate, PlatformNodeRecovery, PlatformNodeCredentialsRead:
		return c.TargetTenantID == 0 && nodeTarget
	default:
		return c.TargetNodeUUID == "" && ValidPlatformCapabilityTarget(c.Action, c.TargetTenantID)
	}
}

func (s *TokenSigner) SignPlatformCapability(c PlatformCapability) (string, error) {
	if s == nil || len(s.key) == 0 {
		return "", ErrInvalidToken
	}
	c.IssuedAt = time.Now().Unix()
	if !validPlatformCapability(c) || c.ExpiresAt <= c.IssuedAt {
		return "", ErrInvalidToken
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	body := "apc1." + encodeSegment(raw)
	return body + "." + s.mac("platform-capability/v1."+body), nil
}

func (s *TokenSigner) VerifyPlatformCapability(token string) (PlatformCapability, error) {
	var out PlatformCapability
	if s == nil || len(s.key) == 0 || len(token) > 8192 {
		return out, ErrInvalidToken
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != "apc1" || !hmac.Equal([]byte(parts[2]), []byte(s.mac("platform-capability/v1."+parts[0]+"."+parts[1]))) {
		return out, ErrInvalidToken
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || json.Unmarshal(raw, &out) != nil || !validPlatformCapability(out) || out.IssuedAt > time.Now().Unix() {
		return PlatformCapability{}, ErrInvalidToken
	}
	if out.ExpiresAt <= time.Now().Unix() {
		return PlatformCapability{}, ErrExpiredToken
	}
	return out, nil
}
