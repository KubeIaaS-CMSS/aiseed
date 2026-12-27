package store

import "time"

const (
	ResourceTypeNode         = "node"
	ResourceTypeGPU          = "gpu"
	ResourceTypeStorage      = "storage"
	ResourceTypeProvider     = "provider"
	ResourceTypeKubeCluster  = "kube_cluster"
	ResourceTypeSlurmCluster = "slurm_cluster"

	GrantActionRead     = "read"
	GrantActionUse      = "use"
	GrantActionManage   = "manage"
	GrantActionTerminal = "terminal"

	GrantStatusActive  = "active"
	GrantStatusRevoked = "revoked"
)

// ResourceGrantActions persists the declared action set as typed columns.
// Implications used for a resource projection are computed by the reader.
type ResourceGrantActions struct {
	Read     bool `gorm:"not null;default:false" json:"read"`
	Use      bool `gorm:"not null;default:false" json:"use"`
	Manage   bool `gorm:"not null;default:false" json:"manage"`
	Terminal bool `gorm:"not null;default:false" json:"terminal"`
}

// TenantResourceGrant authorizes one tenant to use a platform-owned resource.
// Node, GPU and physical storage facts remain platform-owned; this relation is
// the tenant boundary and is rechecked before scheduling or high-risk access.
type TenantResourceGrant struct {
	ID           uint                 `gorm:"primaryKey"`
	TenantID     uint                 `gorm:"index:idx_grant_scope,priority:1;not null"`
	ResourceType string               `gorm:"size:32;index:idx_grant_scope,priority:2;not null"`
	ResourceID   uint                 `gorm:"index:idx_grant_scope,priority:3;not null"`
	Actions      ResourceGrantActions `gorm:"embedded;embeddedPrefix:action_"`
	Status       string               `gorm:"size:16;index;not null;default:'active'"`
	ValidFrom    time.Time            `gorm:"index"`
	ValidUntil   *time.Time
	CreatedBy    uint `gorm:"index"`
	RevokedAt    *time.Time
	Version      uint64 `gorm:"not null;default:1"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
}
