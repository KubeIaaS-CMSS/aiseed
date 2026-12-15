package store

import (
	"errors"

	"gorm.io/gorm"
)

// ErrAPIKeyAdmissionInvalid is returned when a rate limit value is negative.
var ErrAPIKeyAdmissionInvalid = errors.New("rate limit values must be non-negative")

// SetAPIKeyAdmission sets the per-token concurrency and RPM limits. Zero
// means no limit. The limits take effect on the next resolved authentication;
// the in-memory cache is invalidated so the change is seen immediately.
func (s *Store) SetAPIKeyAdmission(prefix string, maxConcurrent, maxRPM int) error {
	if maxConcurrent < 0 || maxRPM < 0 {
		return ErrAPIKeyAdmissionInvalid
	}
	var k APIKey
	err := s.db.Where("prefix = ? AND revoked_at IS NULL", prefix).First(&k).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return err
	}
	if err := s.db.Model(&k).Updates(map[string]any{"max_concurrent": maxConcurrent, "max_rpm": maxRPM}).Error; err != nil {
		return err
	}
	s.apiKeys.forget(prefix)
	s.Bus.PublishChange("apikey", prefix, "admission")
	return nil
}
