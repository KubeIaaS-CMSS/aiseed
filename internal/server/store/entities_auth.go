package store

import "time"

// User is a platform account. A single admin is bootstrapped at startup.
type User struct {
	ID uint `gorm:"primaryKey"`
	// LoginTenantID names the local credential namespace, independently of
	// which tenant the account currently uses. Zero is the platform login.
	LoginTenantID uint   `gorm:"not null;default:0;uniqueIndex:idx_users_local_login,priority:1"`
	Username      string `gorm:"size:64;uniqueIndex:idx_users_local_login,priority:2"`
	PasswordHash  string `gorm:"size:256"` // argon2id
	Role          string `gorm:"size:16"`  // admin | user
	// LoginStatus controls the account across all of its memberships.
	LoginStatus string `gorm:"size:16;not null;default:'active'"`
	// LocalAdmin marks the break-glass floor of the plugin host (ADR 0071,
	// decision 11). It counts only while Role is admin and the request comes
	// from a login session (auth.Claims.LocalAdmin): a demoted user loses it
	// without a write, and a platform token never carries it. Migration 225
	// set it for every administrator; EnsureAdmin and reset-password set it
	// for theirs; users created later start without it.
	LocalAdmin bool `gorm:"not null;default:false"`
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// APIKey authenticates data-plane (/v1) and API access. The prefix is stored in
// clear for O(1) lookup; the full key is verified against an argon2id hash.
// A revoked key stays, so its usage keeps a name; it never authenticates
// again and its prefix is never reused.
//
// Restricted false lets the key reach every deployment. True limits it to the
// deployments granted in api_key_deployments; a restricted key whose grants
// are all gone (the deployments were deleted) reaches none.
type APIKey struct {
	ID     uint   `gorm:"primaryKey"`
	Name   string `gorm:"size:128"`
	Prefix string `gorm:"uniqueIndex;size:16"` // first chars, clear
	Hash   string `gorm:"size:256"`            // argon2id of full key
	UserID uint   `gorm:"index"`
	// TenantID is the sole tenant boundary for this credential. A key never
	// authenticates a request outside the tenant it was issued for.
	TenantID  uint `gorm:"index;not null;default:0"`
	CreatedAt time.Time
	LastUsed  *time.Time
	RevokedAt *time.Time
	// SuspendedAt marks a reversible pause of new /v1 authentication.
	SuspendedAt *time.Time `gorm:"index"`
	ExpiresAt   *time.Time `gorm:"index"` // nil means no expiry
	Restricted  bool
	// PriorityClassID is the priority class the key's requests run at (nil:
	// the default class), PriorityCeilingClassID the highest class a request
	// may ask for (nil: the key's own class), and PriorityPolicy how a
	// request may choose (package priority; empty is the default policy).
	PriorityClassID        *uint  `gorm:"index"`
	PriorityCeilingClassID *uint  `gorm:"index"`
	PriorityPolicy         string `gorm:"size:16;not null;default:''"`
	// MaxConcurrent is the maximum in-flight /v1 requests this key may have.
	// Zero means no limit.
	MaxConcurrent int `gorm:"not null;default:0"`
	// MaxRPM is the maximum new /v1 requests per minute. Zero means no limit.
	MaxRPM int `gorm:"not null;default:0"`
}

// APIKeyDeployment grants a restricted API key one deployment. Rows go with
// the deployment when it is deleted, so a later deployment that happens to
// reuse its ID is never granted by accident.
type APIKeyDeployment struct {
	APIKeyID     uint `gorm:"primaryKey;autoIncrement:false"`
	DeploymentID uint `gorm:"primaryKey;autoIncrement:false;index"`
}

// ManagementSession stores only the hash of a browser or management credential.
// Deleting the row revokes every JWT or Cookie bound to that login.
type ManagementSession struct {
	TokenHash         string `gorm:"primaryKey;size:64"`
	UserID            uint   `gorm:"index"`
	ActiveTenantID    uint   `gorm:"index"`
	MembershipVersion uint64 `gorm:"not null;default:0"`
	CreatedAt         time.Time
	ExpiresAt         time.Time `gorm:"index"`
	AbsoluteExpiresAt time.Time `gorm:"index"`
}
