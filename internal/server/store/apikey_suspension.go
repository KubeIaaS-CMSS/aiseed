package store

import (
	"errors"

	"gorm.io/gorm"
)

// ErrAPIKeySuspensionState is a request to suspend or resume a key whose
// state cannot produce that result, most importantly a revoked key.
var ErrAPIKeySuspensionState = errors.New("inference API key cannot change suspension in its current state")

// SetAPIKeySuspension pauses or resumes new /v1 authentication. Repeating
// the current state succeeds without moving the original pause timestamp.
func (s *Store) SetAPIKeySuspension(prefix string, suspended bool) error {
	changed := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var key APIKey
		err := tx.Select("id", "revoked_at", "suspended_at").Where("prefix = ?", prefix).First(&key).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if key.RevokedAt != nil {
			return ErrAPIKeySuspensionState
		}
		if suspended == (key.SuspendedAt != nil) {
			return nil
		}
		var value any
		if suspended {
			value = s.apiKeys.clock().UTC()
		}
		if err := tx.Model(&APIKey{}).Where("id = ?", key.ID).Update("suspended_at", value).Error; err != nil {
			return err
		}
		changed = true
		return nil
	})
	// A failed write could still have raced with another state change;
	// forcing a cold re-read is safer than trusting the old cache.
	s.apiKeys.forget(prefix)
	if err == nil && changed {
		reason := "resumed"
		if suspended {
			reason = "suspended"
		}
		s.Bus.PublishChange("apikey", prefix, reason)
	}
	return err
}
