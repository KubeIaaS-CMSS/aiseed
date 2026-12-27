package store

import (
	"fmt"
	"time"

	"gorm.io/gorm"
)

// EnsureBatchQuotaReservations repairs the durable accounting marker for
// unfinished batches before the executor resumes them. It is idempotent and
// deliberately runs before any worker can issue inference requests, so a
// restarted process cannot execute a batch outside the tenant concurrency
// limit.
func (s *Store) EnsureBatchQuotaReservations() error {
	rows, err := s.UnfinishedBatches()
	if err != nil {
		return err
	}
	for _, b := range rows {
		if b.TenantID == 0 {
			return fmt.Errorf("batch %q has no tenant", b.ID)
		}
		state := QuotaReservationReserved
		if b.Status == BatchInProgress || b.Status == BatchFinalizing || b.Status == BatchCancelling {
			state = QuotaReservationRunning
		}
		if err := s.db.Transaction(func(tx *gorm.DB) error {
			return reserveTenantResourcesTxState(tx, b.TenantID, "batch", batchReservationID(b.ID), map[string]int64{QuotaBatchBenchmarkConcurrency: 1}, b.CreatedAt.UTC(), state)
		}); err != nil {
			return err
		}
	}
	return nil
}

// StartBatchForTenant moves a validated batch to in_progress; false when it was
// already past validating (a resumed batch, or one cancelled meanwhile).
func (s *Store) StartBatchForTenant(id string, tenantID uint, at time.Time) (bool, error) {
	if tenantID == 0 {
		return false, ErrTenantContextRequired
	}
	return s.startBatch(id, tenantID, at)
}

func batchReservationID(id string) uint {
	var out uint64 = 1469598103934665603
	for i := 0; i < len(id); i++ {
		out ^= uint64(id[i])
		out *= 1099511628211
	}
	out &= 0x7fffffffffffffff
	if out == 0 {
		out = 1
	}
	return uint(out)
}

func (s *Store) startBatch(id string, tenantID uint, at time.Time) (bool, error) {
	var changed bool
	err := s.db.Transaction(func(tx *gorm.DB) error {
		query := tx.Model(&Batch{}).Where("id = ? AND status = ?", id, BatchValidating)
		query = query.Where("tenant_id = ?", tenantID)
		res := query.Updates(map[string]any{"status": BatchInProgress, "in_progress_at": at.UTC()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		changed = true
		return promoteTenantReservationsTx(tx, tenantID, "batch", batchReservationID(id), at.UTC())
	})
	if err == nil && changed {
		s.Bus.PublishChange("batch", id, BatchInProgress)
	}
	return changed, err
}
