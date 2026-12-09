package store

import (
	"sort"
	"time"
)

const (
	TokenKindInference = "inference"
	TokenKindPlatform  = "platform"
)

// TokenDeadline is the metadata needed for expiry reminders, without credential hashes.
type TokenDeadline struct {
	ID        uint
	Kind      string
	Name      string
	Prefix    string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// UpcomingTokenDeadlines follows the management lists' visibility rules:
// administrators see all inference keys, but everyone sees only their own
// platform tokens. Revoked inference keys are excluded; platform revocation deletes the row.
func (s *Store) UpcomingTokenDeadlines(userID uint, admin bool, now, through time.Time) ([]TokenDeadline, error) {
	window := "expires_at > ? AND expires_at <= ?"
	now, through = now.UTC(), through.UTC()
	const columns = "id, name, prefix, created_at, expires_at"
	var inference, platform []TokenDeadline
	keys := s.reader().Model(&APIKey{}).Select(columns).Where(window, now, through).Where("revoked_at IS NULL")
	if !admin {
		keys = keys.Where("user_id = ?", userID)
	}
	if err := keys.Find(&inference).Error; err != nil {
		return nil, err
	}
	if err := s.reader().Model(&PlatformToken{}).Select(columns).Where(window, now, through).Where("user_id = ?", userID).Find(&platform).Error; err != nil {
		return nil, err
	}
	for i := range inference {
		inference[i].Kind = TokenKindInference
	}
	for i := range platform {
		platform[i].Kind = TokenKindPlatform
	}
	out := append(inference, platform...)
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.ExpiresAt.Equal(b.ExpiresAt) {
			return a.ExpiresAt.Before(b.ExpiresAt)
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.ID < b.ID
	})
	return out, nil
}
