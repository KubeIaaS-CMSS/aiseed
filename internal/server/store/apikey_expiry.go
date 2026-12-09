package store

import (
	"errors"
	"time"

	"gorm.io/gorm"
)

const MaxTokenExpiryDays = 3650

var ErrAPIKeyExpiryInvalid = errors.New("invalid inference API key expiry")
var ErrAPIKeyExpiryState = errors.New("inference API key expiry cannot be changed in its current state")

// TokenExpiryBounds is the window for new API token deadlines.
func TokenExpiryBounds(now time.Time) (minimum, maximum time.Time) {
	return now, now.Add(MaxTokenExpiryDays * 24 * time.Hour)
}

func validAPIKeyExpiry(deadline *time.Time, now time.Time) bool {
	minimum, maximum := TokenExpiryBounds(now)
	return deadline == nil || (deadline.After(minimum) && !deadline.After(maximum))
}

// ExpiredAt concerns external authentication, not work already accepted.
func (k APIKey) ExpiredAt(now time.Time) bool {
	return apiKeyExpired(k.ExpiresAt, now)
}

func apiKeyExpired(deadline *time.Time, now time.Time) bool {
	return deadline != nil && !now.Before(*deadline)
}

// RenewalMinimum is the exclusive lower bound for a new deadline. A
// permanent or revoked key cannot be renewed.
func (k APIKey) RenewalMinimum(now time.Time) (time.Time, bool) {
	if k.RevokedAt != nil || k.ExpiresAt == nil {
		return time.Time{}, false
	}
	if k.ExpiresAt.After(now) {
		return k.ExpiresAt.UTC(), true
	}
	return now.UTC(), true
}

// RenewAPIKey changes only the deadline. Confirmation is valid only while
// the key is expired, and a plain renewal must never reactivate a key.
func (s *Store) RenewAPIKey(prefix string, deadline time.Time, confirmExpired bool) error {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// Use the writer connection so renewals and revocations serialize
		// with the read that decides which change is allowed.
		var key APIKey
		err := tx.Select("id", "expires_at", "revoked_at").Where("prefix = ?", prefix).First(&key).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		now := s.apiKeys.clock()
		minimum, allowed := key.RenewalMinimum(now)
		if !allowed || key.ExpiredAt(now) != confirmExpired {
			return ErrAPIKeyExpiryState
		}
		if !deadline.After(minimum) || !validAPIKeyExpiry(&deadline, now) {
			return ErrAPIKeyExpiryInvalid
		}
		return tx.Model(&key).Update("expires_at", deadline.UTC()).Error
	})
	if err == nil {
		s.apiKeys.forget(prefix)
		s.Bus.PublishChange("apikey", prefix, "expiry")
	}
	return err
}
