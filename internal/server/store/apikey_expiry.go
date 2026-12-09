package store

import (
	"errors"
	"time"
)

const MaxTokenExpiryDays = 3650

var ErrAPIKeyExpiryInvalid = errors.New("invalid inference API key expiry")

// TokenExpiryBounds is the issuance window for new API token deadlines.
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
