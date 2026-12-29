package store

import "time"

// TenantQuotaPolicy is one hard limit for a tenant. A zero limit means the
// dimension is unconfigured and therefore unlimited, preserving legacy
// single-tenant behavior until an administrator sets a policy.
type TenantQuotaPolicy struct {
	ID        uint   `gorm:"primaryKey"`
	TenantID  uint   `gorm:"uniqueIndex:idx_tenant_quota_policy,priority:1;index"`
	Dimension string `gorm:"size:32;uniqueIndex:idx_tenant_quota_policy,priority:2"`
	Limit     int64  `gorm:"not null;default:0"`
	UpdatedBy uint   `gorm:"index"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

// TenantQuotaUsage is the monotonic accounting row for one tenant/dimension.
// Active reservations are included in Reserved and count against the hard
// limit before the resource starts.
type TenantQuotaUsage struct {
	ID        uint   `gorm:"primaryKey"`
	TenantID  uint   `gorm:"uniqueIndex:idx_tenant_quota_usage,priority:1;index"`
	Dimension string `gorm:"size:32;uniqueIndex:idx_tenant_quota_usage,priority:2"`
	Reserved  int64  `gorm:"not null;default:0"`
	Running   int64  `gorm:"not null;default:0"`
	UpdatedAt time.Time
}

const (
	QuotaReservationReserved  = "reserved"
	QuotaReservationRunning   = "running"
	QuotaReservationReleasing = "releasing"
	QuotaReservationReleased  = "released"
)

// TenantQuotaReservation records one resource's contribution to a tenant
// quota. One deployment may have one row per dimension so release is
// idempotent and auditable without duplicating the resource's desired state.
type TenantQuotaReservation struct {
	ID           uint       `gorm:"primaryKey"`
	TenantID     uint       `gorm:"index:idx_tenant_quota_reservation_scope,priority:1"`
	Dimension    string     `gorm:"size:32;index:idx_tenant_quota_reservation_scope,priority:2"`
	ResourceType string     `gorm:"size:32;index:idx_tenant_quota_reservation_resource,priority:1"`
	ResourceID   uint       `gorm:"index:idx_tenant_quota_reservation_resource,priority:2"`
	Amount       int64      `gorm:"not null"`
	State        string     `gorm:"size:16;index"`
	ExpiresAt    *time.Time `gorm:"index"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

const (
	QuotaDeployments               = "deployments"
	QuotaInstances                 = "instances"
	QuotaGPUCards                  = "gpu_cards"
	QuotaGPUMemoryBytes            = "gpu_memory_bytes"
	QuotaCPUMilliCores             = "cpu_millicores"
	QuotaMemoryBytes               = "memory_bytes"
	QuotaBenchmarkGPUs             = "benchmark_gpus"
	QuotaBatchBenchmarkConcurrency = "batch_benchmark_concurrency"
	QuotaModelStorageBytes         = "model_storage_bytes"
	QuotaConcurrentRequest         = "concurrent_requests"
)
