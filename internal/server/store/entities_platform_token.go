package store

import "time"

// Platform token scopes retain legacy read/write values and add explicit
// capabilities backed by the platform operation classification.
const (
	PlatformTokenRead            = "read"
	PlatformTokenReversibleWrite = "reversible_write"
	PlatformTokenAllWrite        = "all_write"
	PlatformTokenWrite           = "write"
)

// PlatformToken authenticates the management API and MCP as its user. Only
// the SHA-256 of the token is kept; the clear prefix is for display.
type PlatformToken struct {
	ID         uint       `gorm:"primaryKey"`
	UserID     uint       `gorm:"index"`
	TenantID   uint       `gorm:"index"`
	Name       string     `gorm:"size:128"`
	Prefix     string     `gorm:"size:16"`
	Hash       string     `gorm:"uniqueIndex;size:64"`
	Scope      string     `gorm:"size:32"` // ValidPlatformTokenScope values; legacy values are never rewritten.
	ExpiresAt  *time.Time `gorm:"index"`
	LastUsedAt *time.Time
	CreatedAt  time.Time
}

func ValidPlatformTokenScope(scope string) bool {
	return scope == PlatformTokenRead || scope == PlatformTokenWrite || scope == PlatformTokenReversibleWrite || scope == PlatformTokenAllWrite
}
