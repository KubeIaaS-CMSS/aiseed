package store

import (
	"errors"
	"strconv"
	"sync"
	"time"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/auth"
)

// A platform token is a 256-bit random secret, so it is stored as a SHA-256
// and checked with one indexed read - no argon2id, which once cost the /v1
// gateway 40 ms of CPU per request (apikey_cache.go). Still, every request
// that carries a token would read the token and its user, and an MCP tool
// call reads the API again with the same token; a token that verified is
// therefore remembered for a short while.
const (
	// platformTokenCacheTTL bounds how long a verified token and its user
	// are trusted without re-reading them. Revoking through this store takes
	// effect at once; the TTL covers changes made elsewhere (no API changes a
	// user's role today).
	platformTokenCacheTTL = time.Minute
	// platformTokenCacheMaxEntries bounds memory against token churn.
	platformTokenCacheMaxEntries = 4096
	// platformTokenLastUsedInterval is how often last_used_at is written per
	// token: it answers "is this token still used?", which minutes answer.
	platformTokenLastUsedInterval = time.Minute
)

var (
	ErrPlatformTokenExpiryInvalid = errors.New("invalid platform token expiry")
	ErrPlatformTokenExpiryState   = errors.New("platform token expiry cannot be changed in its current state")
)

type verifiedPlatformToken struct {
	token PlatformToken
	user  User
	until time.Time
}

type platformTokenCache struct {
	mu       sync.Mutex
	verified map[string]verifiedPlatformToken // by token hash
	lastUsed map[uint]time.Time
	// generation advances on every revoke or renewal; a verifier may only remember
	// what it read if none happened since, so a revoke that races a read
	// is never undone by the cache.
	generation uint64
}

func (c *platformTokenCache) lookup(hash string, now time.Time) (verifiedPlatformToken, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.verified[hash]
	if !ok || !now.Before(v.until) {
		return verifiedPlatformToken{}, false
	}
	return v, true
}

func (c *platformTokenCache) snapshot() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

func (c *platformTokenCache) remember(generation uint64, hash string, v verifiedPlatformToken) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if generation != c.generation {
		return
	}
	if c.verified == nil || len(c.verified) >= platformTokenCacheMaxEntries {
		c.verified = map[string]verifiedPlatformToken{}
	}
	c.verified[hash] = v
}

func (c *platformTokenCache) forget(hash string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	delete(c.verified, hash)
}

func (c *platformTokenCache) forgetAccount(userID uint) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	for hash, item := range c.verified {
		if item.token.UserID == userID {
			delete(c.verified, hash)
			delete(c.lastUsed, item.token.ID)
		}
	}
}

// usedAt keeps a remembered token's last use in step with the row.
func (c *platformTokenCache) usedAt(hash string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.verified[hash]; ok {
		v.token.LastUsedAt = &now
		c.verified[hash] = v
	}
}

// dueLastUsed reports whether last_used_at should be written now.
func (c *platformTokenCache) dueLastUsed(id uint, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now.Sub(c.lastUsed[id]) < platformTokenLastUsedInterval {
		return false
	}
	if c.lastUsed == nil {
		c.lastUsed = map[uint]time.Time{}
	}
	c.lastUsed[id] = now
	return true
}

// CreatePlatformToken stores a new token for a user and returns it in full,
// the only time it is ever shown.
func (s *Store) CreatePlatformToken(userID uint, name, scope string, expiresAt *time.Time) (string, *PlatformToken, error) {
	if !ValidPlatformTokenScope(scope) {
		return "", nil, errors.New("unknown platform token scope")
	}
	var full string
	var row *PlatformToken
	err := s.db.Transaction(func(tx *gorm.DB) error {
		memberships, err := listTenantMemberships(tx, userID)
		if err != nil {
			return err
		}
		if len(memberships) == 0 {
			return ErrTenantMembershipRequired
		}
		if len(memberships) != 1 {
			return ErrTenantContextRequired
		}
		full, row = newPlatformToken(userID, memberships[0].TenantID, name, scope, expiresAt)
		return tx.Create(row).Error
	})
	if err != nil {
		return "", nil, err
	}
	return full, row, nil
}

// CreatePlatformTokenForTenant binds a token to the selected tenant. A zero
// tenant is invalid; the membership is checked in the insertion transaction.
func (s *Store) CreatePlatformTokenForTenant(userID, tenantID uint, name, scope string, expiresAt *time.Time) (string, *PlatformToken, error) {
	if tenantID == 0 {
		return "", nil, ErrTenantContextRequired
	}
	if !ValidPlatformTokenScope(scope) {
		return "", nil, errors.New("unknown platform token scope")
	}
	var full string
	var row *PlatformToken
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if _, err := tenantMembershipInDB(tx, userID, tenantID); err != nil {
			return err
		}
		full, row = newPlatformToken(userID, tenantID, name, scope, expiresAt)
		return tx.Create(row).Error
	}); err != nil {
		return "", nil, err
	}
	return full, row, nil
}

func newPlatformToken(userID, tenantID uint, name, scope string, expiresAt *time.Time) (string, *PlatformToken) {
	full, prefix := auth.NewPlatformToken()
	return full, &PlatformToken{UserID: userID, TenantID: tenantID, Name: name, Prefix: prefix,
		Hash: auth.HashPlatformToken(full), Scope: scope, ExpiresAt: expiresAt}
}

// ListPlatformTokens returns a user's tokens, newest first.
func (s *Store) ListPlatformTokens(userID uint) ([]PlatformToken, error) {
	var rows []PlatformToken
	err := s.db.Where("user_id = ?", userID).Order("id desc").Find(&rows).Error
	return rows, err
}

// ListPlatformTokensForTenant keeps credential metadata within the active
// tenant while retaining the user's ownership rule.
func (s *Store) ListPlatformTokensForTenant(userID, tenantID uint) ([]PlatformToken, error) {
	var rows []PlatformToken
	err := s.db.Where("user_id = ? AND tenant_id = ?", userID, tenantID).Order("id desc").Find(&rows).Error
	return rows, err
}

// DeletePlatformToken revokes one of a user's tokens. Another user's token
// reads as not found.
func (s *Store) DeletePlatformToken(userID, id uint) (*PlatformToken, error) {
	return s.DeletePlatformTokenForTenant(userID, 0, id)
}

// DeletePlatformTokenForTenant revokes only a token owned by the user in the
// selected tenant. A zero tenant preserves the legacy Store API.
func (s *Store) DeletePlatformTokenForTenant(userID, tenantID, id uint) (*PlatformToken, error) {
	var row PlatformToken
	query := s.db.Where("id = ? AND user_id = ?", id, userID)
	if tenantID != 0 {
		query = query.Where("tenant_id = ?", tenantID)
	}
	if err := query.First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	err := s.db.Delete(&row).Error
	// Forget the token even when the delete errored: re-reading is always
	// safe, trusting a possibly revoked token is not.
	s.platformTokens.forget(row.Hash)
	if err != nil {
		return nil, err
	}
	// Open streams re-check their credential on this topic, so one opened
	// with this token ends before it forwards another change.
	s.publishManagementSession(strconv.FormatUint(uint64(row.ID), 10), "platform-token-revoked")
	return &row, nil
}

// RenewPlatformToken changes only the deadline of one token owned by the user.
// The secret and scope remain unchanged. Confirmation is required when the
// token has already expired because the operation makes it usable again.
// ExpiredAt reports whether the token's deadline has passed.
func (t PlatformToken) ExpiredAt(now time.Time) bool {
	return t.ExpiresAt != nil && !now.Before(*t.ExpiresAt)
}

// RenewalMinimum is the exclusive lower bound for a new deadline. A
// permanent token (nil ExpiresAt) cannot be renewed.
func (t PlatformToken) RenewalMinimum(now time.Time) (time.Time, bool) {
	if t.ExpiresAt == nil {
		return time.Time{}, false
	}
	if t.ExpiresAt.After(now) {
		return t.ExpiresAt.UTC(), true
	}
	return now.UTC(), true
}

func (s *Store) RenewPlatformToken(userID, id uint, deadline time.Time, confirmExpired bool) error {
	return s.RenewPlatformTokenForTenant(userID, 0, id, deadline, confirmExpired)
}

// RenewPlatformTokenForTenant changes a token deadline only inside the
// selected tenant. A zero tenant preserves the legacy Store API.
func (s *Store) RenewPlatformTokenForTenant(userID, tenantID, id uint, deadline time.Time, confirmExpired bool) error {
	var hash string
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var row PlatformToken
		query := tx.Where("id = ? AND user_id = ?", id, userID)
		if tenantID != 0 {
			query = query.Where("tenant_id = ?", tenantID)
		}
		if err := query.First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		now := time.Now().UTC()
		minimum, allowed := row.RenewalMinimum(now)
		if !allowed || row.ExpiredAt(now) != confirmExpired {
			return ErrPlatformTokenExpiryState
		}
		_, maximum := TokenExpiryBounds(now)
		if !deadline.After(minimum) || deadline.After(maximum) {
			return ErrPlatformTokenExpiryInvalid
		}
		hash = row.Hash
		return tx.Model(&row).Update("expires_at", deadline.UTC()).Error
	})
	if err == nil {
		s.platformTokens.forget(hash)
	}
	return err
}

// VerifyPlatformToken answers the token's row and its user, or false for an
// unknown, expired or orphaned token. A token that verified within
// platformTokenCacheTTL is answered from memory.
func (s *Store) VerifyPlatformToken(presented string) (*PlatformToken, *User, bool) {
	token, user, err := s.CheckPlatformToken(presented)
	return token, user, err == nil
}

// ErrInvalidPlatformToken means the credential is unknown, expired or orphaned.
var ErrInvalidPlatformToken = errors.New("invalid platform token")

// CheckPlatformToken is the gateway verifier with read errors preserved, so
// deferred work can distinguish refusal from an unavailable authentication store.
func (s *Store) CheckPlatformToken(presented string) (*PlatformToken, *User, error) {
	if !auth.IsPlatformToken(presented) {
		return nil, nil, ErrInvalidPlatformToken
	}
	hash := auth.HashPlatformToken(presented)
	now := time.Now().UTC()
	v, ok := s.platformTokens.lookup(hash, now)
	if !ok {
		generation := s.platformTokens.snapshot()
		if err := s.db.Where("hash = ?", hash).First(&v.token).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, nil, ErrInvalidPlatformToken
			}
			return nil, nil, err
		}
		if err := s.db.First(&v.user, v.token.UserID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, nil, ErrInvalidPlatformToken
			}
			return nil, nil, err
		}
		v.until = now.Add(platformTokenCacheTTL)
		s.platformTokens.remember(generation, hash, v)
	}
	if v.user.LoginStatus != LocalAccountActive || (v.token.ExpiresAt != nil && !now.Before(*v.token.ExpiresAt)) {
		return nil, nil, ErrInvalidPlatformToken
	}
	if s.platformTokens.dueLastUsed(v.token.ID, now) {
		s.db.Model(&PlatformToken{}).Where("id = ?", v.token.ID).Update("last_used_at", now)
		v.token.LastUsedAt = &now
		s.platformTokens.usedAt(hash, now)
	}
	return &v.token, &v.user, nil
}
