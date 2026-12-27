package store

import (
	"errors"
	"time"

	"gorm.io/gorm"
)

// SwitchManagementSession atomically replaces the presented login with a
// credential for the selected tenant. Independent logins remain valid. The
// original absolute deadline cannot be extended by switching tenants.
func (s *Store) SwitchManagementSession(hash string, tenantID uint, membershipVersion uint64, idleTTL time.Duration) (string, *ManagementSession, error) {
	if tenantID == 0 {
		return "", nil, ErrTenantContextRequired
	}
	if idleTTL <= 0 {
		return "", nil, errors.New("session lifetime must be positive")
	}
	var raw string
	var replacement *ManagementSession
	err := s.db.Transaction(func(tx *gorm.DB) error {
		user, source, err := managementSessionByHash(tx, hash, time.Now().UTC())
		if err != nil {
			return err
		}
		// Recheck the source in the same transaction as its replacement; a
		// membership revocation after HTTP authentication must still win.
		if source.ActiveTenantID != 0 {
			membership, err := tenantMembershipInDB(tx, user.ID, source.ActiveTenantID)
			if err != nil {
				return err
			}
			if membership.Version != source.MembershipVersion {
				return ErrTenantMembershipInactive
			}
		} else {
			memberships, err := listTenantMemberships(tx, user.ID)
			if err != nil {
				return err
			}
			if len(memberships) == 0 || source.MembershipVersion != 0 {
				return ErrTenantMembershipRequired
			}
		}
		raw, replacement, err = insertManagementSession(tx, user, tenantID, membershipVersion, idleTTL, time.Now().UTC(), source.AbsoluteExpiresAt)
		if err != nil {
			return err
		}
		result := tx.Where("token_hash = ?", hash).Delete(&ManagementSession{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	s.publishManagementSession(hash, "tenant-switched")
	return raw, replacement, nil
}
