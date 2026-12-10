package store

import "errors"

// ErrAPIKeyAdmissionInvalid is returned when a rate limit value is negative.
var ErrAPIKeyAdmissionInvalid = errors.New("rate limit values must be non-negative")

// SetAPIKeyAdmission sets the per-token concurrency and RPM limits. Zero
// means no limit. The limits take effect on the next resolved authentication;
// the in-memory cache is invalidated so the change is seen immediately.
func (s *Store) SetAPIKeyAdmission(prefix string, maxConcurrent, maxRPM int) error {
	if maxConcurrent < 0 || maxRPM < 0 {
		return ErrAPIKeyAdmissionInvalid
	}
	res := s.db.Model(&APIKey{}).Where("prefix = ?", prefix).
		Updates(map[string]any{"max_concurrent": maxConcurrent, "max_rpm": maxRPM})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	s.apiKeys.forget(prefix)
	return nil
}
