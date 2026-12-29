package store

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// QuotaExceededError is returned before a resource is persisted when a hard
// tenant limit would be crossed.
type QuotaExceededError struct {
	TenantID  uint
	Dimension string
	Limit     int64
	Used      int64
	Request   int64
}

func (e *QuotaExceededError) Error() string {
	return fmt.Sprintf("tenant quota exceeded: %s limit=%d used=%d request=%d", e.Dimension, e.Limit, e.Used, e.Request)
}

var ErrTenantQuotaDimension = errors.New("unsupported tenant quota dimension")
var ErrTenantQuotaReleasing = errors.New("tenant quota reservation is releasing")

const tenantQuotaReservationTTL = 30 * time.Minute

// Durable owners converge through their lifecycle or recovery scan. A lease
// must never reclaim their reserved bytes merely because a process was quiet
// for thirty minutes.
const TenantRequestQuotaResourceType = "proxy_request"

func reservationExpiry(resourceType string, now time.Time) *time.Time {
	if resourceType != TenantRequestQuotaResourceType {
		return nil
	}
	expires := now.Add(tenantQuotaReservationTTL)
	return &expires
}

// tenantQuotaDimensions lists the limits with an enforcing reservation path.
func tenantQuotaDimensions() []string {
	return []string{QuotaBatchBenchmarkConcurrency, QuotaBenchmarkGPUs, QuotaCPUMilliCores, QuotaDeployments,
		QuotaGPUCards, QuotaGPUMemoryBytes, QuotaInstances, QuotaMemoryBytes, QuotaModelStorageBytes, QuotaConcurrentRequest}
}

// SetTenantQuota creates or updates one tenant hard limit. A zero limit means
// unlimited for backward compatibility; negative limits are invalid.
func (s *Store) SetTenantQuota(tenantID uint, dimension string, limit int64, updatedBy uint) error {
	if tenantID == 0 || limit < 0 {
		return errors.New("invalid tenant quota")
	}
	if !slices.Contains(tenantQuotaDimensions(), dimension) {
		return ErrTenantQuotaDimension
	}
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if _, err := lockQuotaTenant(tx, tenantID); err != nil {
			return err
		}
		var row TenantQuotaPolicy
		err := tx.Where("tenant_id = ? AND dimension = ?", tenantID, dimension).First(&row).Error
		if err == nil || errors.Is(err, gorm.ErrRecordNotFound) {
			if dimension == QuotaModelStorageBytes && row.Limit == 0 && limit > 0 {
				if err := backfillModelFileQuotaTx(tx, tenantID); err != nil {
					return err
				}
			}
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if err := tx.Create(&TenantQuotaPolicy{TenantID: tenantID, Dimension: dimension, Limit: limit, UpdatedBy: updatedBy}).Error; err != nil {
				return err
			}
			return appendAuditEventTx(tx, &AuditEvent{TenantID: tenantID, ActorTenantID: tenantID, ActorUserID: updatedBy, Action: "quota.update", ResourceType: "tenant_quota", ResourceID: dimension, ResultCode: "OK", Details: auditDetails(map[string]any{"dimension": dimension, "limit": limit})})
		}
		if err != nil {
			return err
		}
		if err := tx.Model(&row).Updates(map[string]any{"limit": limit, "updated_by": updatedBy}).Error; err != nil {
			return err
		}
		return appendAuditEventTx(tx, &AuditEvent{TenantID: tenantID, ActorTenantID: tenantID, ActorUserID: updatedBy, Action: "quota.update", ResourceType: "tenant_quota", ResourceID: dimension, ResultCode: "OK", Details: auditDetails(map[string]any{"dimension": dimension, "limit": limit})})
	})
	return err
}

// TenantQuota returns the configured policy and current active usage.
func (s *Store) TenantQuota(tenantID uint, dimension string) (TenantQuotaPolicy, TenantQuotaUsage, error) {
	var policy TenantQuotaPolicy
	var usage TenantQuotaUsage
	if tenantID == 0 {
		return policy, usage, ErrTenantContextRequired
	}
	if err := s.reader().Where("tenant_id = ? AND dimension = ?", tenantID, dimension).First(&policy).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return policy, usage, err
	}
	if err := s.reader().Where("tenant_id = ? AND dimension = ?", tenantID, dimension).First(&usage).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return policy, usage, err
	}
	return policy, usage, nil
}

type TenantQuotaView struct {
	Dimension string `json:"dimension"`
	Limit     int64  `json:"limit"`
	Reserved  int64  `json:"reserved"`
	Running   int64  `json:"running"`
}

func (s *Store) ListTenantQuotas(tenantID uint) ([]TenantQuotaView, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	dimensions := tenantQuotaDimensions()
	var policies []TenantQuotaPolicy
	var usages []TenantQuotaUsage
	if err := s.reader().Transaction(func(tx *gorm.DB) error {
		if err := tx.Select("dimension", "limit").Where("tenant_id = ? AND dimension IN ?", tenantID, dimensions).Find(&policies).Error; err != nil {
			return err
		}
		return tx.Select("dimension", "reserved", "running").Where("tenant_id = ? AND dimension IN ?", tenantID, dimensions).Find(&usages).Error
	}); err != nil {
		return nil, err
	}
	byDimension := make(map[string]TenantQuotaView, len(dimensions))
	for _, usage := range usages {
		byDimension[usage.Dimension] = TenantQuotaView{Reserved: usage.Reserved, Running: usage.Running}
	}
	for _, policy := range policies {
		row := byDimension[policy.Dimension]
		row.Limit = policy.Limit
		byDimension[policy.Dimension] = row
	}
	rows := make([]TenantQuotaView, 0, len(dimensions))
	for _, dimension := range dimensions {
		row := byDimension[dimension]
		row.Dimension = dimension
		rows = append(rows, row)
	}
	return rows, nil
}

// ReserveTenantResources atomically accounts a set of dimensions for one
// resource. Reservations are immediately marked running because deployment
// creation reserves desired capacity before the controller starts replicas.
func (s *Store) ReserveTenantResources(tenantID uint, resourceType string, resourceID uint, amounts map[string]int64) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	if resourceID == 0 || resourceType == "" {
		return ErrNotFound
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		if err := reserveTenantResourcesTx(tx, tenantID, resourceType, resourceID, amounts, now); err != nil {
			return err
		}
		return tx.Model(&TenantQuotaReservation{}).
			Where("tenant_id = ? AND resource_type = ? AND resource_id = ? AND state = ?", tenantID, resourceType, resourceID, QuotaReservationRunning).
			Updates(map[string]any{"expires_at": nil, "updated_at": now}).Error
	})
}

func reserveTenantResourcesTx(tx *gorm.DB, tenantID uint, resourceType string, resourceID uint, amounts map[string]int64, now time.Time) error {
	return reserveTenantResourcesTxState(tx, tenantID, resourceType, resourceID, amounts, now, QuotaReservationRunning)
}

// ReserveTenantResourcesPending accounts capacity before an external or
// asynchronous operation has started. The reservation counts against the
// hard limit but remains in the reserved bucket until explicitly promoted.
func (s *Store) ReserveTenantResourcesPending(tenantID uint, resourceType string, resourceID uint, amounts map[string]int64) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	if resourceID == 0 || resourceType == "" {
		return ErrNotFound
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		return reserveTenantResourcesTxState(tx, tenantID, resourceType, resourceID, amounts, now, QuotaReservationReserved)
	})
}

// lockQuotaTenant serializes policy and reservation changes, including the
// first hold when no usage or reservation row exists yet. SQLite serializes
// writes on the store's single writer; row-locking backends lock the owner.
func lockQuotaTenant(tx *gorm.DB, tenantID uint) (Tenant, error) {
	var tenant Tenant
	if tenantID == 0 {
		return tenant, ErrTenantContextRequired
	}
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "status").First(&tenant, tenantID).Error
	return tenant, err
}

func reserveTenantResourcesTxState(tx *gorm.DB, tenantID uint, resourceType string, resourceID uint, amounts map[string]int64, now time.Time, targetState string) error {
	if targetState != QuotaReservationReserved && targetState != QuotaReservationRunning {
		return fmt.Errorf("invalid quota reservation state %q", targetState)
	}
	return reconcileReservationsTx(tx, tenantID, resourceType, resourceID, amounts, targetState, now, false)
}

// Reconcile all dimensions of one owner in a fixed order. A promotion keeps
// the durable amounts; a release supplies an empty desired footprint.
func reconcileReservationsTx(tx *gorm.DB, tenantID uint, resourceType string, resourceID uint, amounts map[string]int64, targetState string, now time.Time, promote bool) error {
	tenant, err := lockQuotaTenant(tx, tenantID)
	if err != nil {
		return err
	}
	if resourceID == 0 || resourceType == "" {
		return ErrNotFound
	}
	var active []TenantQuotaReservation
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ? AND resource_type = ? AND resource_id = ? AND state <> ?", tenantID, resourceType, resourceID, QuotaReservationReleased).Order("dimension").Find(&active).Error; err != nil {
		return err
	}
	current := make(map[string]TenantQuotaReservation, len(active))
	desired := make(map[string]int64, len(active)+len(amounts))
	for dim, amount := range amounts {
		if dim == "" || amount < 0 {
			return errors.New("invalid quota dimension or amount")
		}
		desired[dim] = amount
	}
	for _, r := range active {
		if _, ok := current[r.Dimension]; ok || r.Amount <= 0 {
			return errors.New("inconsistent active quota reservation")
		}
		if r.State == QuotaReservationReleasing {
			return ErrTenantQuotaReleasing
		}
		if r.State != QuotaReservationRunning && r.State != QuotaReservationReserved {
			return errors.New("inconsistent active quota reservation")
		}
		current[r.Dimension] = r
		if promote {
			desired[r.Dimension] = r.Amount
		} else if _, ok := desired[r.Dimension]; !ok {
			desired[r.Dimension] = 0
		}
	}
	for _, dim := range slices.Sorted(maps.Keys(desired)) {
		old, amount := current[dim], desired[dim]
		if old.Amount == amount && (amount == 0 || old.State == targetState) {
			continue
		}
		if tenant.Status != TenantStatusActive && (amount > old.Amount || (amount > 0 && old.State != targetState)) {
			return ErrTenantSuspended
		}
		if err := adjustQuotaUsageTx(tx, tenantID, dim, old, amount, targetState, now); err != nil {
			return err
		}
		if old.ID == 0 {
			row := TenantQuotaReservation{TenantID: tenantID, Dimension: dim, ResourceType: resourceType, ResourceID: resourceID, Amount: amount, State: targetState, CreatedAt: now, UpdatedAt: now}
			if targetState == QuotaReservationReserved {
				row.ExpiresAt = reservationExpiry(resourceType, now)
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			continue
		}
		changes := map[string]any{"state": QuotaReservationReleased, "updated_at": now}
		if amount > 0 {
			changes["amount"] = amount
			changes["state"] = targetState
			if targetState == QuotaReservationReserved {
				changes["expires_at"] = reservationExpiry(resourceType, now)
			} else {
				changes["expires_at"] = nil
			}
		}
		if err := tx.Model(&old).Updates(changes).Error; err != nil {
			return err
		}
	}
	return nil
}

func adjustQuotaUsageTx(tx *gorm.DB, tenantID uint, dim string, old TenantQuotaReservation, amount int64, state string, now time.Time) error {
	if old.ID == 0 {
		row := TenantQuotaUsage{TenantID: tenantID, Dimension: dim}
		conflict := clause.OnConflict{Columns: []clause.Column{{Name: "tenant_id"}, {Name: "dimension"}}, DoNothing: true}
		if err := tx.Clauses(conflict).Create(&row).Error; err != nil {
			return err
		}
	}
	var u TenantQuotaUsage
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ? AND dimension = ?", tenantID, dim).First(&u).Error; err != nil {
		return err
	}
	if u.Reserved < 0 || u.Running < 0 || u.Running > math.MaxInt64-u.Reserved {
		return errors.New("invalid tenant quota usage")
	}
	used := u.Reserved + u.Running
	reserved, running := u.Reserved, u.Running
	if old.State == QuotaReservationReserved {
		reserved -= old.Amount
	} else {
		running -= old.Amount
	}
	if reserved < 0 || running < 0 {
		return errors.New("quota usage below active reservation")
	}
	delta := amount - old.Amount
	if delta > 0 {
		var policy TenantQuotaPolicy
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ? AND dimension = ?", tenantID, dim).First(&policy).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if policy.Limit > 0 && delta > policy.Limit-used {
			return &QuotaExceededError{TenantID: tenantID, Dimension: dim, Limit: policy.Limit, Used: used, Request: delta}
		}
		if delta > math.MaxInt64-used {
			return errors.New("tenant quota usage overflow")
		}
	}
	if state == QuotaReservationReserved {
		reserved += amount
	} else {
		running += amount
	}
	result := tx.Model(&u).Where("reserved = ? AND running = ?", u.Reserved, u.Running).Updates(map[string]any{"reserved": reserved, "running": running, "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrStateChanged
	}
	return nil
}

func (s *Store) PromoteTenantReservations(tenantID uint, resourceType string, resourceID uint) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		if err := promoteTenantReservationsTx(tx, tenantID, resourceType, resourceID, now); err != nil {
			return err
		}
		return tx.Model(&TenantQuotaReservation{}).
			Where("tenant_id = ? AND resource_type = ? AND resource_id = ? AND state = ?", tenantID, resourceType, resourceID, QuotaReservationRunning).
			Updates(map[string]any{"expires_at": nil, "updated_at": now}).Error
	})
}

func promoteTenantReservationsTx(tx *gorm.DB, tenantID uint, resourceType string, resourceID uint, now time.Time) error {
	return reconcileReservationsTx(tx, tenantID, resourceType, resourceID, nil, QuotaReservationRunning, now, true)
}

// BeginTenantReservationRelease marks a reservation as releasing while it is
// still counted against the tenant. Running usage is moved into the reserved
// bucket so completion can release it without adding another origin column.
func (s *Store) BeginTenantReservationRelease(tenantID uint, resourceType string, resourceID uint) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		return beginTenantReservationReleaseTx(tx, tenantID, resourceType, resourceID, time.Now().UTC())
	})
}

func beginTenantReservationReleaseTx(tx *gorm.DB, tenantID uint, resourceType string, resourceID uint, now time.Time) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	if resourceID == 0 || resourceType == "" {
		return ErrNotFound
	}
	if _, err := lockQuotaTenant(tx, tenantID); err != nil {
		return err
	}
	var rows []TenantQuotaReservation
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ? AND resource_type = ? AND resource_id = ? AND state IN ?", tenantID, resourceType, resourceID, []string{QuotaReservationReserved, QuotaReservationRunning}).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		if row.State == QuotaReservationRunning {
			var usage TenantQuotaUsage
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ? AND dimension = ?", tenantID, row.Dimension).First(&usage).Error; err != nil {
				return err
			}
			if usage.Running < row.Amount || usage.Reserved > math.MaxInt64-row.Amount {
				return errors.New("quota usage below active reservation")
			}
			result := tx.Model(&usage).Where("reserved = ? AND running = ?", usage.Reserved, usage.Running).
				Updates(map[string]any{"reserved": usage.Reserved + row.Amount, "running": usage.Running - row.Amount, "updated_at": now})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrStateChanged
			}
		}
		if err := tx.Model(&row).Updates(map[string]any{"state": QuotaReservationReleasing, "expires_at": nil, "updated_at": now}).Error; err != nil {
			return err
		}
	}
	return nil
}

// CompleteTenantReservationRelease finishes physical cleanup and removes the
// reservation's amount from usage. Repeating it is a no-op.
func (s *Store) CompleteTenantReservationRelease(tenantID uint, resourceType string, resourceID uint) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		return completeTenantReservationReleaseTx(tx, tenantID, resourceType, resourceID, time.Now().UTC())
	})
}

func completeTenantReservationReleaseTx(tx *gorm.DB, tenantID uint, resourceType string, resourceID uint, now time.Time) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	if resourceID == 0 || resourceType == "" {
		return ErrNotFound
	}
	if _, err := lockQuotaTenant(tx, tenantID); err != nil {
		return err
	}
	var rows []TenantQuotaReservation
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ? AND resource_type = ? AND resource_id = ? AND state = ?", tenantID, resourceType, resourceID, QuotaReservationReleasing).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		var usage TenantQuotaUsage
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ? AND dimension = ?", tenantID, row.Dimension).First(&usage).Error; err != nil {
			return err
		}
		if usage.Reserved < row.Amount {
			return errors.New("quota usage below releasing reservation")
		}
		result := tx.Model(&usage).Where("reserved = ? AND running = ?", usage.Reserved, usage.Running).
			Updates(map[string]any{"reserved": usage.Reserved - row.Amount, "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrStateChanged
		}
		if err := tx.Model(&row).Updates(map[string]any{"state": QuotaReservationReleased, "expires_at": nil, "updated_at": now}).Error; err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ReleaseTenantReservations(tenantID uint, resourceType string, resourceID uint) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		if err := beginTenantReservationReleaseTx(tx, tenantID, resourceType, resourceID, now); err != nil {
			return err
		}
		return completeTenantReservationReleaseTx(tx, tenantID, resourceType, resourceID, now)
	})
}

// RenewTenantReservations extends the lease of pending reservations owned by
// one operation. Pending reservations are used for work whose completion is
// observed asynchronously; renewing keeps a long-running request or transfer
// counted without allowing the recovery sweep to reclaim it prematurely.
func (s *Store) RenewTenantReservations(tenantID uint, resourceType string, resourceID uint) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	if resourceID == 0 || resourceType == "" {
		return ErrNotFound
	}
	if resourceType != TenantRequestQuotaResourceType {
		return ErrNotFound
	}
	now := time.Now().UTC()
	return s.db.Transaction(func(tx *gorm.DB) error {
		if _, err := lockQuotaTenant(tx, tenantID); err != nil {
			return err
		}
		res := tx.Model(&TenantQuotaReservation{}).
			Where("tenant_id = ? AND resource_type = ? AND resource_id = ? AND state = ?", tenantID, resourceType, resourceID, QuotaReservationReserved).
			Where("expires_at > ?", now).
			Updates(map[string]any{"expires_at": reservationExpiry(resourceType, now), "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrNotFound
		}
		return nil
	})
}

func releaseTenantReservationsTx(tx *gorm.DB, tenantID uint, resourceType string, resourceID uint, now time.Time) error {
	if err := beginTenantReservationReleaseTx(tx, tenantID, resourceType, resourceID, now); err != nil {
		return err
	}
	return completeTenantReservationReleaseTx(tx, tenantID, resourceType, resourceID, now)
}

// SweepExpiredTenantReservations releases pending reservations whose owner did
// not complete the external operation before its lease expired. It is safe to
// run repeatedly and after a process restart.
func (s *Store) SweepExpiredTenantReservations(now time.Time) (int, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var keys []struct {
		TenantID     uint
		ResourceType string
		ResourceID   uint
	}
	if err := s.reader().Model(&TenantQuotaReservation{}).
		Select("tenant_id, resource_type, resource_id").
		Where("resource_type = ? AND state = ? AND expires_at <= ?", TenantRequestQuotaResourceType, QuotaReservationReserved, now).
		Group("tenant_id, resource_type, resource_id").Scan(&keys).Error; err != nil {
		return 0, err
	}
	count := 0
	for _, key := range keys {
		released := false
		err := s.db.Transaction(func(tx *gorm.DB) error {
			var err error
			released, err = releaseExpiredTenantReservationTx(tx, key.TenantID, key.ResourceType, key.ResourceID, now)
			return err
		})
		if err != nil {
			return count, err
		}
		if released {
			count++
		}
	}
	return count, nil
}

// releaseExpiredTenantReservationTx rechecks the complete owner state while
// holding the tenant and reservation rows. A reservation can be promoted or
// renewed after the sweep's candidate query; only an owner whose active rows
// are all still expired pending reservations may be released.
func releaseExpiredTenantReservationTx(tx *gorm.DB, tenantID uint, resourceType string, resourceID uint, now time.Time) (bool, error) {
	if resourceType != TenantRequestQuotaResourceType {
		return false, nil
	}
	if tenantID == 0 {
		return false, ErrTenantContextRequired
	}
	if resourceID == 0 || resourceType == "" {
		return false, ErrNotFound
	}
	if _, err := lockQuotaTenant(tx, tenantID); err != nil {
		return false, err
	}
	var rows []TenantQuotaReservation
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("tenant_id = ? AND resource_type = ? AND resource_id = ? AND state <> ?", tenantID, resourceType, resourceID, QuotaReservationReleased).
		Find(&rows).Error; err != nil {
		return false, err
	}
	if len(rows) == 0 {
		return false, nil
	}
	for _, row := range rows {
		if row.State != QuotaReservationReserved || row.ExpiresAt == nil || row.ExpiresAt.After(now) {
			return false, nil
		}
	}
	if err := beginTenantReservationReleaseTx(tx, tenantID, resourceType, resourceID, now); err != nil {
		return false, err
	}
	if err := completeTenantReservationReleaseTx(tx, tenantID, resourceType, resourceID, now); err != nil {
		return false, err
	}
	return true, nil
}
