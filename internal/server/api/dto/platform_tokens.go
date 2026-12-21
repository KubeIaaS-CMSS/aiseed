package dto

import (
	"encoding/json"
	"time"
)

// PlatformToken is a platform API token as listed: never the secret.
type PlatformToken struct {
	ID               uint                      `json:"id"`
	Name             string                    `json:"name"`
	Prefix           string                    `json:"prefix"`
	Scope            string                    `json:"scope"` // read | write
	CreatedAt        time.Time                 `json:"created_at"`
	ExpiresAt        *time.Time                `json:"expires_at"`
	RemainingSeconds *int64                    `json:"remaining_seconds,omitempty"`
	Expired          bool                      `json:"expired,omitempty"`
	LastUsedAt       *time.Time                `json:"last_used_at"`
	RenewExpiry      *PlatformTokenRenewExpiry `json:"renew_expiry,omitempty"`
}

type PlatformTokenRenewExpiry struct {
	TokenExpiryPolicy
	RequiresConfirmation bool `json:"requires_confirmation"`
}

type PlatformTokenList struct {
	List[PlatformToken]
	Scopes       []string          `json:"scopes"`
	ExpiryPolicy TokenExpiryPolicy `json:"expiry_policy"`
}

// PlatformTokenRequest creates a token. Scope defaults to read. The two
// expiry formats are mutually exclusive.
type PlatformTokenRequest struct {
	Name          string          `json:"name"`
	Scope         string          `json:"scope,omitempty"`
	ExpiresInDays json.RawMessage `json:"expires_in_days,omitempty"`
	ExpiresAt     json.RawMessage `json:"expires_at,omitempty"`
}

// PlatformTokenCreated carries the full token, shown this once.
type PlatformTokenCreated struct {
	Token string        `json:"token"`
	Item  PlatformToken `json:"item"`
}
