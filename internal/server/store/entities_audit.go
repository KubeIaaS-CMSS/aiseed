package store

import "time"

// AuditEvent is an append-only, tenant-scoped record of a control-plane
// decision. Details contains only structured non-secret parameters.
type AuditEvent struct {
	ID       uint `gorm:"primaryKey"`
	TenantID uint `gorm:"index:idx_audit_tenant_created,priority:1"`
	// ActorTenantID is the tenant selected by the authenticated principal when
	// the event was created. It is separate from TenantID so a platform
	// administrator's cross-tenant action can name both sides explicitly.
	ActorTenantID  uint      `gorm:"index"`
	TargetTenantID *uint     `gorm:"index"`
	ActorUserID    uint      `gorm:"index"`
	PrincipalKind  string    `gorm:"size:32;not null;default:''"`
	Action         string    `gorm:"size:64;index"`
	ResourceType   string    `gorm:"size:32;index:idx_audit_resource,priority:1"`
	ResourceID     string    `gorm:"size:128;index:idx_audit_resource,priority:2"`
	ResultCode     string    `gorm:"size:64;index"`
	CorrelationID  string    `gorm:"size:128;index"`
	Reason         string    `gorm:"size:512"`
	Details        string    `gorm:"type:text"` // JSON object; never credentials or file contents
	PreviousHash   string    `gorm:"size:64"`
	IntegrityHash  string    `gorm:"size:64;uniqueIndex"`
	CreatedAt      time.Time `gorm:"index:idx_audit_tenant_created,priority:2"`
}
