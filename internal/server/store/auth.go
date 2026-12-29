package store

import (
	"crypto/sha256"
	"errors"
	"strconv"
	"time"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/priority"
)

// apiKeyTenantForUser resolves an implicit tenant only when a user has one
// active membership. Multi-tenant callers must use a tenant-scoped method.
func (s *Store) apiKeyTenantForUser(userID uint) (uint, error) {
	if s == nil || !s.db.Migrator().HasTable(&Tenant{}) || !s.db.Migrator().HasTable(&TenantMembership{}) {
		return 0, ErrTenantMembershipRequired
	}
	if userID == 0 {
		var tenant Tenant
		if err := s.db.Where("slug = ? AND status = ?", defaultTenantSlug, TenantStatusActive).First(&tenant).Error; err != nil {
			return 0, ErrTenantContextRequired
		}
		return tenant.ID, nil
	}
	var memberships []TenantMembership
	if err := s.db.Where("user_id = ? AND status = ?", userID, MembershipStatusActive).Order("tenant_id").Find(&memberships).Error; err != nil {
		return 0, err
	}
	switch len(memberships) {
	case 0:
		return 0, ErrTenantMembershipRequired
	case 1:
		if memberships[0].TenantID == 0 {
			return 0, ErrTenantContextRequired
		}
		return memberships[0].TenantID, nil
	default:
		return 0, ErrTenantContextRequired
	}
}

// EnsureAdmin creates the admin user if none exists, returning (username,
// generatedPassword, created). When created is false the password is "".
// The administrator it creates is a local administrator (User.LocalAdmin).
func (s *Store) EnsureAdmin(username, password string) (string, string, bool, error) {
	var count int64
	if err := s.db.Model(&User{}).Count(&count).Error; err != nil {
		return "", "", false, err
	}
	if count > 0 {
		return username, "", false, nil
	}
	if password == "" {
		var err error
		password, err = auth.NewPassword()
		if err != nil {
			return "", "", false, err
		}
	}
	if err := auth.ValidatePassword(password); err != nil {
		return "", "", false, err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return "", "", false, err
	}
	u := &User{Username: username, PasswordHash: hash, Role: "admin", LocalAdmin: true}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(u).Error; err != nil {
			return err
		}
		return ensureDefaultMembership(tx, u)
	}); err != nil {
		return "", "", false, err
	}
	return username, password, true, nil
}

// VerifyUser checks a username/password pair.
func (s *Store) VerifyUser(username, password string) (*User, bool) {
	u, err := s.AuthenticateUser(username, password)
	return u, err == nil
}

// AuthenticateUser distinguishes rejected credentials from storage failures.
func (s *Store) AuthenticateUser(username, password string) (*User, error) {
	return authenticateLocalUser(s.db.Where("login_tenant_id = 0 AND username = ?", username), password)
}

// AuthenticateUserByID verifies the password for an already identified
// account. Session actions must not resolve the account by its display name.
func (s *Store) AuthenticateUserByID(userID uint, password string) (*User, error) {
	if userID == 0 {
		return nil, ErrNotFound
	}
	return authenticateLocalUser(s.db.Where("id = ?", userID), password)
}

func authenticateLocalUser(query *gorm.DB, password string) (*User, error) {
	var u User
	if err := query.First(&u).Error; err != nil {
		return nil, sessionLookupError(err)
	}
	if !auth.VerifyPassword(password, u.PasswordHash) || u.LoginStatus != LocalAccountActive {
		return nil, ErrNotFound
	}
	return &u, nil
}

// SetUserPassword replaces a user's password hash.
func (s *Store) SetUserPassword(username, password string) error {
	return s.setUserPassword(password, false, "login_tenant_id = 0 AND username = ?", username)
}

// RecoverUserPassword is SetUserPassword for the offline reset-password
// command: it also restores the break-glass floor (User.LocalAdmin) of an
// administrator, so whoever can run the server's binary on its host can
// always manage plugins again. A user who is not an administrator keeps the
// flag as it was; it counts only for administrators.
func (s *Store) RecoverUserPassword(username, password string) error {
	return s.setUserPassword(password, true, "login_tenant_id = 0 AND username = ?", username)
}

// ChangeVerifiedUserPassword requires the password snapshot that was just
// checked. A concurrent reset or change must not be overwritten by a stale
// request, and the same transaction ends existing sessions.
func (s *Store) ChangeVerifiedUserPassword(user *User, password string) error {
	if user == nil || user.ID == 0 || user.PasswordHash == "" {
		return ErrNotFound
	}
	return s.setUserPassword(password, false, "id = ? AND password_hash = ? AND login_status = ?", user.ID, user.PasswordHash, LocalAccountActive)
}

func (s *Store) setUserPassword(password string, restoreFloor bool, where string, args ...any) error {
	if err := auth.ValidatePassword(password); err != nil {
		return err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	var user User
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where(where, args...).First(&user).Error; err != nil {
			return sessionLookupError(err)
		}
		updated := tx.Model(&user).Where(where, args...).Update("password_hash", hash)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return ErrNotFound
		}
		if restoreFloor && user.Role == "admin" {
			if err := tx.Model(&user).Update("local_admin", true).Error; err != nil {
				return err
			}
		}
		return tx.Where("user_id = ?", user.ID).Delete(&ManagementSession{}).Error
	})
	if err != nil {
		return err
	}
	s.publishManagementSession(strconv.FormatUint(uint64(user.ID), 10), "password-changed")
	return nil
}

// CreateAPIKey generates and stores a new API key that reaches every
// deployment, returning the full key once.
func (s *Store) CreateAPIKey(name string, userID uint) (fullKey string, err error) {
	tenantID, err := s.apiKeyTenantForUser(userID)
	if err != nil {
		return "", err
	}
	return s.CreateScopedAPIKeyForTenant(name, userID, tenantID, APIKeyScope{})
}

// CreateAPIKeyForTenant is the unrestricted convenience form used by
// tenant-aware management callers and migration tests.
func (s *Store) CreateAPIKeyForTenant(name string, userID, tenantID uint) (string, error) {
	return s.CreateScopedAPIKeyForTenant(name, userID, tenantID, APIKeyScope{})
}

// ListAPIKeys returns key metadata (never the secret), revoked keys included.
func (s *Store) ListAPIKeys() ([]APIKey, error) {
	var ks []APIKey
	err := s.db.Order("id desc").Find(&ks).Error
	return ks, err
}

// ListAPIKeysForTenant returns only credentials owned by the selected tenant.
func (s *Store) ListAPIKeysForTenant(tenantID uint) ([]APIKey, error) {
	var ks []APIKey
	err := s.reader().Where("tenant_id = ?", tenantID).Order("id desc").Find(&ks).Error
	return ks, err
}

// UserAPIKeys lists only the recorded user's keys, revoked keys included.
func (s *Store) UserAPIKeys(userID uint) ([]APIKey, error) {
	var keys []APIKey
	err := s.reader().Where("user_id = ?", userID).Order("id desc").Find(&keys).Error
	return keys, err
}

// UserAPIKeysForTenant lists a user's credentials within one tenant.
func (s *Store) UserAPIKeysForTenant(userID, tenantID uint) ([]APIKey, error) {
	var keys []APIKey
	err := s.reader().Where("user_id = ? AND tenant_id = ?", userID, tenantID).Order("id desc").Find(&keys).Error
	return keys, err
}

// APIKeyOwner returns a key's immutable owner, including a revoked key so
// its owner may repeat a revoke. It never loads the secret hash.
func (s *Store) APIKeyOwner(prefix string) (uint, error) {
	var key APIKey
	err := s.reader().Select("user_id").Where("prefix = ?", prefix).First(&key).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, ErrNotFound
	}
	return key.UserID, err
}

// APIKeyOwnerTenant returns immutable owner and tenant metadata for a key.
func (s *Store) APIKeyOwnerTenant(prefix string) (uint, uint, error) {
	var key APIKey
	err := s.reader().Select("user_id", "tenant_id").Where("prefix = ?", prefix).First(&key).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, 0, ErrNotFound
	}
	return key.UserID, key.TenantID, err
}

// RevokeAPIKey stops a key authenticating, keeping its row (and so its name
// in the usage it has). An unknown prefix returns ErrNotFound; an already
// revoked key remains a no-op.
func (s *Store) RevokeAPIKey(prefix string) error {
	changed := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&APIKey{}).Where("prefix = ? AND revoked_at IS NULL", prefix).
			Update("revoked_at", time.Now().UTC())
		if result.Error != nil {
			return result.Error
		}
		changed = result.RowsAffected > 0
		if changed {
			return nil
		}
		// The UPDATE acquires SQLite's writer before this existence check, so
		// a concurrent create cannot turn an unmatched target into a live key
		// that we acknowledge without revoking.
		var existing APIKey
		err := tx.Select("id").Where("prefix = ?", prefix).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return err
	})
	// Forget the key even when the write errored: re-verifying against the
	// database is always safe, trusting a possibly revoked key is not.
	s.apiKeys.forget(prefix)
	if err == nil && changed {
		s.Bus.PublishChange("apikey", prefix, "revoked")
	}
	return err
}

// APIKeyIdentity is who presented a valid API key: the key, its owner and
// the deployments it may call (see Allows). Deployments is shared with the
// cache and must not be modified.
type APIKeyIdentity struct {
	KeyID       uint
	UserID      uint
	TenantID    uint
	Restricted  bool
	Deployments map[uint]struct{}
	// Priority is the key's priority class binding (package priority).
	Priority priority.Binding
	// MaxConcurrent and MaxRPM are the key's admission limits; zero means
	// no limit. The gateway checks them before routing.
	MaxConcurrent int
	MaxRPM        int
}

// VerifyAPIKey validates a presented key (prefix lookup + argon2id verify) and
// touches LastUsed.
func (s *Store) VerifyAPIKey(presented string) bool {
	_, ok := s.ResolveAPIKey(presented)
	return ok
}

// ResolveAPIKey is VerifyAPIKey that also says which key and owner the
// secret belongs to; the gateway attributes each request to them.
func (s *Store) ResolveAPIKey(presented string) (APIKeyIdentity, bool) {
	digest := sha256.Sum256([]byte(presented))
	if cached, ok := s.apiKeys.lookup(digest); ok {
		return s.admitAPIKey(cached.identity, cached.deadline)
	}
	call, leader := s.apiKeys.join(digest)
	if !leader {
		<-call.done
		if !call.ok {
			return APIKeyIdentity{}, false
		}
		return s.admitAPIKey(call.identity, call.deadline)
	}
	defer s.apiKeys.finish(digest, call)
	generation := s.apiKeys.snapshot()
	var k APIKey
	if err := s.db.Where("prefix = ? AND revoked_at IS NULL AND suspended_at IS NULL", auth.PrefixOf(presented)).
		First(&k).Error; err != nil {
		// Not found and read errors both reject; neither is cached.
		return APIKeyIdentity{}, false
	}
	if k.ExpiredAt(s.apiKeys.clock()) || !verifyAPIKeyHash(presented, k.Hash) {
		return APIKeyIdentity{}, false
	}
	identity := APIKeyIdentity{KeyID: k.ID, UserID: k.UserID, TenantID: k.TenantID, Restricted: k.Restricted, Priority: k.priorityBinding()}
	identity.MaxConcurrent = k.MaxConcurrent
	identity.MaxRPM = k.MaxRPM
	if k.Restricted {
		set, err := apiKeyDeploymentSet(s.db, k.ID)
		if err != nil {
			// Rejected and not cached, like a failed key read.
			return APIKeyIdentity{}, false
		}
		identity.Deployments = set
	}
	s.apiKeys.remember(generation, digest, verifiedAPIKey{identity: identity, prefix: k.Prefix, deadline: k.ExpiresAt})
	acceptedIdentity, ok := s.admitAPIKey(identity, k.ExpiresAt)
	call.identity, call.deadline, call.ok = identity, k.ExpiresAt, ok
	return acceptedIdentity, ok
}

func (s *Store) admitAPIKey(identity APIKeyIdentity, deadline *time.Time) (APIKeyIdentity, bool) {
	if identity.TenantID == 0 {
		return APIKeyIdentity{}, false
	}
	var status string
	if err := s.reader().Model(&Tenant{}).Select("status").Where("id = ?", identity.TenantID).Scan(&status).Error; err != nil || status != TenantStatusActive {
		return APIKeyIdentity{}, false
	}
	ok, now, due := s.apiKeys.admit(identity.KeyID, deadline)
	if !ok {
		return APIKeyIdentity{}, false
	}
	if due {
		s.db.Model(&APIKey{}).Where("id = ?", identity.KeyID).Update("last_used", now)
	}
	return identity, true
}
