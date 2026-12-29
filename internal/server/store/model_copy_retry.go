package store

import (
	"errors"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/auth"
)

// RetryModelCopy changes only the failed intent whose worker the caller has
// confirmed stopped. A concurrent replacement or successful completion wins.
func (s *Store) RetryModelCopy(id uint, transferID string) error {
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&ModelFile{}).Where("id = ? AND transfer_id = ? AND acquisition = ? AND state IN ?", id, transferID, proto.ModelAcquireCopy, []string{proto.MFFailed, proto.MFInsufficientDisk}).Updates(map[string]any{
			"state": proto.MFPending, "transfer_id": auth.NewUUID(), "rate_bps": 0, "message": "",
		})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrStateChanged
		}
		var row ModelFile
		if err := tx.First(&row, id).Error; err != nil {
			return err
		}
		return syncModelFileQuotaTx(tx, &row)
	}); err != nil {
		return err
	}
	s.publishModelFile(id, proto.MFPending)
	return nil
}

// SetModelCopyRate changes pacing without changing the acquisition method.
func (s *Store) SetModelCopyRate(ref FileRef, rateLimitKiB int) error {
	if rateLimitKiB < 0 {
		return errors.New("model copy rate limit must be non-negative")
	}
	return refQuery(s.db.Model(&ModelFile{}), s.resolveRef(ref)).Where("acquisition = ?", proto.ModelAcquireCopy).Update("rate_limit", rateLimitKiB).Error
}
