package store

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"aiseed.ai/aiseed/internal/server/auth"
)

const MaxLocalUsernameRunes = 64

var ErrLocalAccountNameInvalid = errors.New("invalid local account username")

func migrateTenantLocalAccounts(db *gorm.DB) error {
	m := db.Migrator()
	// Historical replay fixtures start before the users table exists; the
	// baseline schema creates the column and index from the entity later, as
	// with addUserLocalAdmin.
	if !m.HasTable(&User{}) {
		return nil
	}
	if !m.HasColumn(&User{}, "LoginTenantID") {
		if err := m.AddColumn(&User{}, "LoginTenantID"); err != nil {
			return err
		}
	}
	if !m.HasIndex(&User{}, "idx_users_local_login") {
		if err := m.CreateIndex(&User{}, "idx_users_local_login"); err != nil {
			return err
		}
	}
	if m.HasIndex(&User{}, "idx_users_username") {
		return m.DropIndex(&User{}, "idx_users_username")
	}
	return nil
}

// AuthenticateTenantLocalUser resolves the credential by login namespace and
// username. It deliberately does not select the account's active membership.
func (s *Store) AuthenticateTenantLocalUser(slug, username, password string) (*User, error) {
	slug = normalizeTenantSlug(slug)
	if slug == "" {
		return nil, ErrNotFound
	}
	namespace := s.db.Model(&Tenant{}).Select("id").Where("slug = ?", slug)
	return authenticateLocalUser(s.db.Where("login_tenant_id = (?) AND username = ?", namespace, username), password)
}

// RecoverTenantLocalUserPassword is used by the site operator's offline
// reset command. The tenant selector cannot target a platform login.
func (s *Store) RecoverTenantLocalUserPassword(slug, username, password string) error {
	slug = normalizeTenantSlug(slug)
	if slug == "" {
		return ErrNotFound
	}
	namespace := s.db.Model(&Tenant{}).Select("id").Where("slug = ?", slug)
	return s.setUserPassword(password, false, "login_tenant_id = (?) AND username = ?", namespace, username)
}

// CreateTenantLocalAccount provisions a new local credential and its initial
// membership atomically. Existing account membership uses a separate path.
func (s *Store) CreateTenantLocalAccount(actor auth.Principal, username, password, role, correlationID string) (TenantMemberView, error) {
	if actor.TenantID == 0 {
		return TenantMemberView{}, ErrTenantContextRequired
	}
	if actor.UserID == 0 || actor.MembershipVersion == 0 || actor.CredentialKind != "management_session" ||
		!auth.TenantRoleAllows(actor.TenantRole, auth.TenantRoleAdmin) {
		return TenantMemberView{}, ErrTenantMembershipInactive
	}
	username = strings.TrimSpace(username)
	if username == "" || !utf8.ValidString(username) || utf8.RuneCountInString(username) > MaxLocalUsernameRunes || strings.ContainsFunc(username, unicode.IsControl) {
		return TenantMemberView{}, ErrLocalAccountNameInvalid
	}
	if !validTenantRole(role) {
		return TenantMemberView{}, errors.New("invalid tenant member role")
	}
	if err := auth.ValidatePassword(password); err != nil {
		return TenantMemberView{}, err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return TenantMemberView{}, err
	}
	user := User{LoginTenantID: actor.TenantID, Username: username, PasswordHash: hash, Role: "user"}
	membership := TenantMembership{TenantID: actor.TenantID, Role: role, Status: MembershipStatusActive, Version: 1}
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	err = s.db.Transaction(func(tx *gorm.DB) error {
		current, err := tenantMembershipInDB(tx, actor.UserID, actor.TenantID)
		if err != nil {
			return err
		}
		if current.Version != actor.MembershipVersion || current.Role != TenantRoleAdmin {
			return ErrTenantMembershipInactive
		}
		created := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "login_tenant_id"}, {Name: "username"}}, DoNothing: true}).Create(&user)
		if created.Error != nil {
			return created.Error
		}
		if created.RowsAffected != 1 {
			return ErrTenantMemberExists
		}
		membership.UserID = user.ID
		if err := tx.Create(&membership).Error; err != nil {
			return err
		}
		event := AuditEvent{TenantID: actor.TenantID, ActorTenantID: actor.TenantID, ActorUserID: actor.UserID,
			PrincipalKind: actor.CredentialKind, CorrelationID: correlationID, Action: "account.create", ResourceType: "user",
			ResourceID: fmt.Sprint(user.ID), ResultCode: "OK", Details: auditDetails(map[string]any{"role": role})}
		if err := appendAuditEventTx(tx, &event); err != nil {
			return errors.Join(ErrAuditWriteFailed, err)
		}
		return nil
	})
	if err != nil {
		return TenantMemberView{}, err
	}
	return TenantMemberView{UserID: user.ID, Username: user.Username, Role: role, Status: membership.Status, Version: membership.Version, CreatedAt: membership.CreatedAt}, nil
}
