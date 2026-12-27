package dto

import "time"

// APIKey is the API view of a key (never includes the secret).
type APIKey struct {
	// ID correlates safe key metadata with usage analytics, including unused keys.
	ID uint `json:"id"`
	// UserID is the recorded owner; zero means a historical unassigned key.
	UserID   uint       `json:"user_id"`
	Name     string     `json:"name"`
	Prefix   string     `json:"prefix"`
	LastUsed *time.Time `json:"last_used,omitempty"`
	Created  time.Time  `json:"created_at"`
	// Revoked is when the key was revoked; a revoked key never authenticates
	// and is listed so its past usage keeps a name.
	Revoked          *time.Time    `json:"revoked_at,omitempty"`
	SuspendedAt      *time.Time    `json:"suspended_at,omitempty"`
	ExpiresAt        *time.Time    `json:"expires_at"`
	RemainingSeconds *int64        `json:"remaining_seconds,omitempty"`
	Status           string        `json:"status"`
	Actions          APIKeyActions `json:"actions"`
	// AllDeployments: the key may call every deployment. Otherwise only
	// Deployments, which may have become empty when they were all deleted.
	AllDeployments bool               `json:"all_deployments"`
	Deployments    []APIKeyDeployment `json:"deployments"`
	// Priority is the key's request priority binding.
	Priority APIKeyPriority `json:"priority"`
	// MaxConcurrent is the per-token in-flight request limit; zero means no limit.
	MaxConcurrent int `json:"max_concurrent"`
	// MaxRPM is the per-token requests-per-minute limit; zero means no limit.
	MaxRPM int `json:"max_rpm"`
}

type APIKeyActions struct {
	EditScope     bool               `json:"edit_scope"`
	EditPriority  bool               `json:"edit_priority"`
	EditAdmission bool               `json:"edit_admission"`
	Revoke        bool               `json:"revoke"`
	Suspend       bool               `json:"suspend"`
	Resume        bool               `json:"resume"`
	RenewExpiry   *APIKeyRenewExpiry `json:"renew_expiry,omitempty"`
}

type APIKeyRenewExpiry struct {
	TokenExpiryPolicy
	RequiresConfirmation bool `json:"requires_confirmation"`
}

type TokenExpiryPolicy struct {
	MinExclusive time.Time `json:"min_exclusive"`
	MaxInclusive time.Time `json:"max_inclusive"`
}

// ExpiringToken is the caller-visible metadata shared by overview and notices.
type ExpiringToken struct {
	Kind             string `json:"kind"`
	Name             string `json:"name"`
	Prefix           string `json:"prefix"`
	RemainingSeconds int64  `json:"remaining_seconds"`
}

type TokenExpiryNotice struct {
	ExpiringToken
	ThresholdDays int `json:"threshold_days"`
}

type APIKeyList struct {
	List[APIKey]
	ExpiryPolicy    TokenExpiryPolicy `json:"expiry_policy"`
	CreateAdmission bool              `json:"create_admission"`
}

// APIKeyDeployment is a deployment a restricted API key may call.
type APIKeyDeployment struct {
	ID         uint   `json:"id"`
	Name       string `json:"name"`
	ServedName string `json:"served_name"`
}
