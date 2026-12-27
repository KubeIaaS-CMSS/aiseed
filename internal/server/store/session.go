package store

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/auth"
)

// CreateManagementSession creates a revocable credential after verifying that
// the password snapshot used at login still matches the account in storage.
func (s *Store) CreateManagementSession(user *User, idleTTL, maxTTL time.Duration) (string, *ManagementSession, error) {
	activeTenantID, membershipVersion, err := s.defaultTenantForUser(user)
	if err != nil {
		return "", nil, err
	}
	return s.CreateManagementSessionForTenant(user, activeTenantID, membershipVersion, idleTTL, maxTTL)
}

// CreateManagementSessionForTenant creates a session bound to one explicitly
// validated tenant membership. A zero tenant is only a selection session for
// an account with multiple active memberships; it grants no business access.
func (s *Store) CreateManagementSessionForTenant(user *User, tenantID uint, membershipVersion uint64, idleTTL, maxTTL time.Duration) (string, *ManagementSession, error) {
	if user == nil {
		return "", nil, ErrNotFound
	}
	if idleTTL <= 0 || maxTTL <= 0 {
		return "", nil, errors.New("session lifetimes must be positive")
	}
	var raw string
	var session *ManagementSession
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var current User
		if err := tx.Where("id = ? AND password_hash = ? AND login_status = ?", user.ID, user.PasswordHash, LocalAccountActive).First(&current).Error; err != nil {
			return sessionLookupError(err)
		}
		var err error
		now := time.Now().UTC()
		raw, session, err = insertManagementSession(tx, &current, tenantID, membershipVersion, idleTTL, now, now.Add(maxTTL))
		return err
	})
	if err != nil {
		return "", nil, err
	}
	return raw, session, nil
}

func insertManagementSession(db *gorm.DB, user *User, tenantID uint, membershipVersion uint64, idleTTL time.Duration, now, absolute time.Time) (string, *ManagementSession, error) {
	if !absolute.After(now) {
		return "", nil, ErrNotFound
	}
	if tenantID == 0 {
		memberships, err := listTenantMemberships(db, user.ID)
		if err != nil {
			return "", nil, err
		}
		if len(memberships) == 0 {
			return "", nil, ErrTenantMembershipRequired
		}
		if len(memberships) < 2 || membershipVersion != 0 {
			return "", nil, ErrTenantContextRequired
		}
	} else {
		membership, err := tenantMembershipInDB(db, user.ID, tenantID)
		if err != nil {
			return "", nil, err
		}
		if membershipVersion != 0 && membershipVersion != membership.Version {
			return "", nil, ErrTenantMembershipInactive
		}
		membershipVersion = membership.Version
	}
	if err := db.Where("expires_at <= ? OR absolute_expires_at <= ?", now, now).Delete(&ManagementSession{}).Error; err != nil {
		return "", nil, err
	}
	raw := auth.NewToken(32)
	if raw == "" {
		return "", nil, errors.New("could not generate management session credential")
	}
	session := &ManagementSession{TokenHash: HashToken(raw), UserID: user.ID, ActiveTenantID: tenantID, MembershipVersion: membershipVersion, CreatedAt: now, ExpiresAt: now.Add(idleTTL), AbsoluteExpiresAt: absolute}
	if session.ExpiresAt.After(absolute) {
		session.ExpiresAt = absolute
	}
	if err := db.Create(session).Error; err != nil {
		return "", nil, err
	}
	return raw, session, nil
}

func (s *Store) defaultTenantForUser(user *User) (uint, uint64, error) {
	if user == nil || user.ID == 0 {
		return 0, 0, ErrNotFound
	}
	memberships, err := s.ListTenantMemberships(user.ID)
	if err != nil {
		return 0, 0, err
	}
	if len(memberships) == 0 {
		return 0, 0, ErrTenantMembershipRequired
	}
	if len(memberships) != 1 {
		return 0, 0, nil
	}
	return memberships[0].TenantID, memberships[0].Version, nil
}

// ManagementSessionByHash reads the account and session in one database
// snapshot. Roles and revocations are always read from authoritative storage.
//
// It runs on every authenticated management request, so it reads through the
// read pool: on the writer's single connection each request queued behind
// whatever status-update write was in flight (see Store.readDB). WAL readers
// see every committed revocation, so nothing is served stale.
func (s *Store) ManagementSessionByHash(hash string) (*User, *ManagementSession, error) {
	var user *User
	var session *ManagementSession
	err := s.reader().Transaction(func(tx *gorm.DB) error {
		var err error
		user, session, err = managementSessionByHash(tx, hash, time.Now().UTC())
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return user, session, nil
}

func managementSessionByHash(db *gorm.DB, hash string, now time.Time) (*User, *ManagementSession, error) {
	var session ManagementSession
	if err := db.Where("token_hash = ? AND expires_at > ? AND absolute_expires_at > ?", hash, now, now).First(&session).Error; err != nil {
		return nil, nil, sessionLookupError(err)
	}
	var user User
	if err := db.First(&user, session.UserID).Error; err != nil {
		return nil, nil, sessionLookupError(err)
	}
	if user.LoginStatus != LocalAccountActive {
		return nil, nil, ErrNotFound
	}
	return &user, &session, nil
}

func sessionLookupError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	return err
}

// RenewManagementSession extends an existing live session without exceeding
// its absolute deadline. A deleted or expired session can never be renewed.
func (s *Store) RenewManagementSession(hash string, idleTTL time.Duration) (*ManagementSession, error) {
	if idleTTL <= 0 {
		return nil, errors.New("session lifetime must be positive")
	}
	var session *ManagementSession
	err := s.db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		var err error
		_, session, err = managementSessionByHash(tx, hash, now)
		if err != nil {
			return err
		}
		session.ExpiresAt = now.Add(idleTTL)
		if session.ExpiresAt.After(session.AbsoluteExpiresAt) {
			session.ExpiresAt = session.AbsoluteExpiresAt
		}
		return tx.Model(&ManagementSession{}).Where("token_hash = ?", hash).Update("expires_at", session.ExpiresAt).Error
	})
	if err != nil {
		return nil, err
	}
	return session, nil
}

// DeleteManagementSession revokes only the presented login, including when
// called again after its first successful deletion.
func (s *Store) DeleteManagementSession(hash string) error {
	if err := s.db.Where("token_hash = ?", hash).Delete(&ManagementSession{}).Error; err != nil {
		return err
	}
	s.publishManagementSession(hash, "deleted")
	return nil
}

func (s *Store) publishManagementSession(key, reason string) {
	if s.Bus != nil {
		s.Bus.PublishChange("management-session", key, reason)
	}
}
