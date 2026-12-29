package store

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/proto"
)

const modelFileQuotaResourceType = "model_file"

var ErrModelFileQuotaSizeUnknown = errors.New("model file size is unknown; the tenant storage limit cannot be checked")

// modelFileQuotaFootprint returns the amount and lifecycle bucket that should
// count against the owning tenant. Failed/absent/canceled rows no longer hold
// bytes; pending and active transfers remain reserved until completion.
func modelFileQuotaFootprint(tx *gorm.DB, mf *ModelFile) (uint, int64, string, error) {
	if mf == nil || mf.ModelID == 0 {
		return 0, 0, "", ErrNotFound
	}
	var model Model
	if err := tx.Select("id", "tenant_id", "weight_bytes").First(&model, mf.ModelID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// Historical rows can outlive a model definition during cleanup or
			// migration. They have no tenant owner and therefore cannot affect a
			// tenant hard limit; leave their existing lifecycle to the caller.
			return 0, 0, "", nil
		}
		return 0, 0, "", err
	}
	if model.TenantID == 0 {
		// Legacy unowned rows are quarantined by the tenant-scoped APIs and are
		// intentionally not assigned to a tenant by quota accounting.
		return 0, 0, "", nil
	}
	switch mf.State {
	case proto.MFPresent, proto.MFRegistered:
		amount := max(mf.SizeBytes, mf.Downloaded)
		if amount <= 0 {
			amount = model.WeightBytes
		}
		return model.TenantID, max(0, amount), QuotaReservationRunning, nil
	case proto.MFPending, proto.MFDownloading, proto.MFSyncing, proto.MFDownloadRequired, proto.MFInsufficientDisk, proto.MFDeleting:
		return model.TenantID, max(mf.SizeBytes, mf.Downloaded, model.WeightBytes, 0), QuotaReservationReserved, nil
	default:
		return model.TenantID, 0, "", nil
	}
}

// syncModelFileQuotaTx reconciles one model-file row with the durable tenant
// reservation. Existing holds stay tracked even when the limit is disabled.
func syncModelFileQuotaTx(tx *gorm.DB, mf *ModelFile) error {
	tenantID, amount, state, err := modelFileQuotaFootprint(tx, mf)
	if err != nil || tenantID == 0 {
		return err
	}
	// Serialize with limit changes even when the old policy was unlimited.
	if _, err := lockQuotaTenant(tx, tenantID); err != nil {
		return err
	}
	var policy TenantQuotaPolicy
	policyErr := tx.Where("tenant_id = ? AND dimension = ?", tenantID, QuotaModelStorageBytes).First(&policy).Error
	if policyErr != nil && !errors.Is(policyErr, gorm.ErrRecordNotFound) {
		return policyErr
	}
	if policy.Limit <= 0 {
		var active int64
		if err := tx.Model(&TenantQuotaReservation{}).
			Where("tenant_id = ? AND resource_type = ? AND resource_id = ? AND state <> ?", tenantID, modelFileQuotaResourceType, mf.ID, QuotaReservationReleased).
			Count(&active).Error; err != nil {
			return err
		}
		if active == 0 {
			return nil
		}
	}
	if policy.Limit > 0 && state != "" && amount == 0 {
		return ErrModelFileQuotaSizeUnknown
	}
	if amount == 0 {
		return releaseModelFileQuotaTx(tx, mf)
	}
	return reconcileReservationsTx(tx, tenantID, modelFileQuotaResourceType, mf.ID,
		map[string]int64{QuotaModelStorageBytes: amount}, state, nowUTC(), false)
}

// When a positive limit is first enabled, record already-existing files while
// the old policy is still unlimited. Setting a limit below existing usage
// blocks growth without making the existing copies disappear.
func backfillModelFileQuotaTx(tx *gorm.DB, tenantID uint) error {
	var rows []ModelFile
	untracked := tx.Model(&TenantQuotaReservation{}).Select("resource_id").
		Where("tenant_id = ? AND resource_type = ? AND dimension = ? AND state <> ?", tenantID, modelFileQuotaResourceType, QuotaModelStorageBytes, QuotaReservationReleased)
	return tx.Where("model_id IN (?) AND id NOT IN (?)",
		tx.Model(&Model{}).Select("id").Where("tenant_id = ?", tenantID), untracked).
		FindInBatches(&rows, 100, func(_ *gorm.DB, _ int) error {
			for i := range rows {
				row := &rows[i]
				_, amount, state, err := modelFileQuotaFootprint(tx, row)
				if err != nil {
					return err
				}
				if amount == 0 {
					continue
				}
				if err := reconcileReservationsTx(tx, tenantID, modelFileQuotaResourceType, row.ID,
					map[string]int64{QuotaModelStorageBytes: amount}, state, nowUTC(), false); err != nil {
					return err
				}
				if row.State == proto.MFDeleting {
					if err := beginModelFileQuotaReleaseTx(tx, row); err != nil {
						return err
					}
				}
			}
			return nil
		}).Error
}

func modelFileQuotaOwner(tx *gorm.DB, mf *ModelFile) (uint, error) {
	if mf == nil || mf.ID == 0 || mf.ModelID == 0 {
		return 0, nil
	}
	var tenantID uint
	err := tx.Model(&Model{}).Where("id = ?", mf.ModelID).Pluck("tenant_id", &tenantID).Error
	return tenantID, err
}

func beginModelFileQuotaReleaseTx(tx *gorm.DB, mf *ModelFile) error {
	tenantID, err := modelFileQuotaOwner(tx, mf)
	if err != nil || tenantID == 0 {
		return err
	}
	return beginTenantReservationReleaseTx(tx, tenantID, modelFileQuotaResourceType, mf.ID, nowUTC())
}

func releaseModelFileQuotaTx(tx *gorm.DB, mf *ModelFile) error {
	tenantID, err := modelFileQuotaOwner(tx, mf)
	if err != nil || tenantID == 0 {
		return err
	}
	return releaseTenantReservationsTx(tx, tenantID, modelFileQuotaResourceType, mf.ID, nowUTC())
}

// deleteModelFileRowsTx settles metadata-only cascades in the same transaction
// that removes their rows. Parent cleanup has already crossed the physical
// deletion boundary, so these rows must not leave tenant storage usage behind.
func deleteModelFileRowsTx(tx *gorm.DB, query *gorm.DB) error {
	var rows []ModelFile
	if err := query.Find(&rows).Error; err != nil {
		return err
	}
	for i := range rows {
		if err := releaseModelFileQuotaTx(tx, &rows[i]); err != nil {
			if errors.Is(err, ErrNotFound) {
				continue
			}
			return err
		}
	}
	return query.Delete(&ModelFile{}).Error
}

func nowUTC() time.Time { return time.Now().UTC() }
