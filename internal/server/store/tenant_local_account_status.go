package store

import (
	"errors"
	"strconv"
	"time"

	"gorm.io/gorm"
)

const (
	LocalAccountActive    = "active"
	LocalAccountSuspended = "suspended"
	LocalAccountLocked    = "locked"
)

var ErrLocalAccountStatusInvalid = errors.New("invalid local account login status")

const TenantLocalAccountPageSize = 100

type TenantLocalAccountView struct {
	ID          uint
	Username    string
	LoginStatus string
}

func tenantLocalAccountScope(db *gorm.DB, tenantID uint) *gorm.DB {
	return db.Model(&User{}).Where("login_tenant_id = ? AND role = ? AND local_admin = ?", tenantID, "user", false)
}

// TenantLocalAccountsPage returns only local credentials of the requested
// namespace. An account invited to this tenant is not managed by this tenant.
func (s *Store) TenantLocalAccountsPage(tenantID, after uint) ([]TenantLocalAccountView, uint, error) {
	if tenantID == 0 {
		return nil, 0, ErrTenantContextRequired
	}
	var rows []TenantLocalAccountView
	if err := tenantLocalAccountScope(s.reader(), tenantID).Select("id", "username", "login_status").Where("id > ?", after).
		Order("id").Limit(TenantLocalAccountPageSize + 1).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	if len(rows) > TenantLocalAccountPageSize {
		rows = rows[:TenantLocalAccountPageSize]
		return rows, rows[len(rows)-1].ID, nil
	}
	return rows, 0, nil
}

func migrateLocalAccountLoginStatus(db *gorm.DB) error {
	if !db.Migrator().HasTable(&User{}) {
		return nil
	}
	if db.Migrator().HasColumn(&User{}, "LoginStatus") {
		return nil
	}
	return db.Migrator().AddColumn(&User{}, "LoginStatus")
}

func activeTenantAdmins(db *gorm.DB) *gorm.DB {
	return db.Table("tenant_memberships AS m").Joins("JOIN users AS u ON u.id = m.user_id").
		Where("m.role = ? AND m.status = ? AND u.login_status = ?", TenantRoleAdmin, MembershipStatusActive, LocalAccountActive)
}

// UpdatePlatformTenantLocalAccountStatus changes login eligibility across all
// of an account's memberships. The caller must verify the explicit platform
// capability for the account's login tenant before entering this operation.
func (s *Store) UpdatePlatformTenantLocalAccountStatus(tenantID, userID uint, status string, event AuditEvent) error {
	if tenantID == 0 || userID == 0 {
		return ErrNotFound
	}
	if !validTenantPlatformAudit(event) {
		return ErrAuditCrossTenantReasonRequired
	}
	if status != LocalAccountActive && status != LocalAccountLocked && status != LocalAccountSuspended {
		return ErrLocalAccountStatusInvalid
	}
	changed := false
	err := func() error {
		auditChainMu.Lock()
		defer auditChainMu.Unlock()
		return s.db.Transaction(func(tx *gorm.DB) error {
			var account User
			// A tenant capability cannot manage platform accounts, including the
			// recovery administrator, or guess an account in another namespace.
			if err := tenantLocalAccountScope(tx, tenantID).First(&account, userID).Error; err != nil {
				return sessionLookupError(err)
			}
			if account.LoginStatus == status {
				return nil
			}
			previous := account.LoginStatus
			if previous == LocalAccountActive && status != LocalAccountActive {
				var orphaned int64
				otherAdmin := activeTenantAdmins(tx).Select("1").Where("m.tenant_id = owned.tenant_id AND m.user_id <> ?", userID)
				if err := tx.Table("tenant_memberships AS owned").Where("owned.user_id = ? AND owned.role = ? AND owned.status = ?", userID, TenantRoleAdmin, MembershipStatusActive).
					Where("NOT EXISTS (?)", otherAdmin).Count(&orphaned).Error; err != nil {
					return err
				}
				if orphaned != 0 {
					return ErrTenantLastAdmin
				}
			}
			if err := tx.Model(&account).Update("login_status", status).Error; err != nil {
				return err
			}
			if err := tx.Model(&TenantMembership{}).Where("user_id = ?", userID).
				Updates(map[string]any{"version": gorm.Expr("version + 1"), "updated_at": time.Now().UTC()}).Error; err != nil {
				return err
			}
			if err := tx.Where("user_id = ?", userID).Delete(&ManagementSession{}).Error; err != nil {
				return err
			}
			// These tokens act as the user. Inference keys have separate
			// ownership and revocation and are not management credentials.
			if err := tx.Where("user_id = ?", userID).Delete(&PlatformToken{}).Error; err != nil {
				return err
			}
			event.TenantID, event.TargetTenantID = tenantID, &tenantID
			event.Action, event.ResourceType, event.ResourceID, event.ResultCode = "platform.account.status", "user", strconv.FormatUint(uint64(userID), 10), "OK"
			event.Details = auditDetails(map[string]any{"status": status, "previous_status": previous})
			if err := appendAuditEventTx(tx, &event); err != nil {
				return errors.Join(ErrAuditWriteFailed, err)
			}
			changed = true
			return nil
		})
	}()
	if err == nil && changed {
		s.platformTokens.forgetAccount(userID)
		s.publishManagementSession(strconv.FormatUint(uint64(userID), 10), "account-status-changed")
	}
	return err
}
