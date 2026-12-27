package store

import (
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
)

const (
	TenantStatusActive    = "active"
	TenantStatusSuspended = "suspended"
	TenantStatusDeleting  = "deleting"

	MembershipStatusActive    = "active"
	MembershipStatusSuspended = "suspended"
	MembershipStatusLocked    = "locked"

	TenantRoleViewer   = auth.TenantRoleViewer
	TenantRoleOperator = auth.TenantRoleOperator
	TenantRoleAdmin    = auth.TenantRoleAdmin
)

// Tenant is the durable ownership boundary for tenant-scoped resources.
// Platform facts such as nodes and GPUs intentionally do not reference it.
type Tenant struct {
	ID        uint   `gorm:"primaryKey"`
	Slug      string `gorm:"uniqueIndex;size:64"`
	Name      string `gorm:"size:128"`
	Status    string `gorm:"size:16;not null;default:'active';index"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

// TenantMembership binds a stable local account to one tenant. Version is
// incremented whenever status or role changes so sessions can be invalidated
// without trusting a cached client-side role.
type TenantMembership struct {
	ID        uint   `gorm:"primaryKey"`
	TenantID  uint   `gorm:"uniqueIndex:idx_tenant_membership_scope,priority:1;index"`
	UserID    uint   `gorm:"uniqueIndex:idx_tenant_membership_scope,priority:2;index"`
	Role      string `gorm:"size:32;not null"`
	Status    string `gorm:"size:16;not null;default:'active';index"`
	Version   uint64 `gorm:"not null;default:1"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

// TenantMembershipView is the narrow read model used by authentication APIs.
type TenantMembershipView struct {
	TenantID    uint
	Slug        string
	Name        string
	TenantState string
	Role        string
	Status      string
	Version     uint64
}
