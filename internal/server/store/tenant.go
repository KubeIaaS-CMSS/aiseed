package store

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

const defaultTenantSlug = "default"

// EnsureDefaultMembership assigns the bootstrap account to the installation's
// initial tenant. It grants no access to platform nodes, storage or terminals.
func (s *Store) EnsureDefaultMembership(user *User) error {
	if user == nil || user.ID == 0 {
		return ErrNotFound
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		return ensureDefaultMembership(tx, user)
	})
}

func ensureDefaultMembership(db *gorm.DB, user *User) error {
	tenant, err := ensureDefaultTenant(db)
	if err != nil {
		return err
	}
	var membership TenantMembership
	err = db.Where("tenant_id = ? AND user_id = ?", tenant.ID, user.ID).First(&membership).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		role := TenantRoleViewer
		if user.Role == "admin" {
			role = TenantRoleAdmin
		}
		return db.Create(&TenantMembership{TenantID: tenant.ID, UserID: user.ID, Role: role, Status: MembershipStatusActive, Version: 1}).Error
	}
	return err
}

func ensureDefaultTenant(db *gorm.DB) (*Tenant, error) {
	var tenant Tenant
	err := db.Where("slug = ?", defaultTenantSlug).First(&tenant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		tenant = Tenant{Slug: defaultTenantSlug, Name: "Default", Status: TenantStatusActive}
		if err := db.Create(&tenant).Error; err != nil {
			return nil, err
		}
		return &tenant, nil
	}
	return &tenant, err
}

// DefaultTenant returns the installation tenant used by bootstrap and test
// harness setup. Callers that need request-scoped access must use a Principal
// tenant instead; this helper does not grant any resource permissions.
func (s *Store) DefaultTenant() (*Tenant, error) {
	if s == nil {
		return nil, ErrNotFound
	}
	return ensureDefaultTenant(s.db)
}

// ActiveTenantIDs returns tenant IDs eligible for tenant-scoped background
// projections. It keeps callers from reaching through Store.DB for metadata.
func (s *Store) ActiveTenantIDs() ([]uint, error) {
	var ids []uint
	err := s.reader().Model(&Tenant{}).Where("status = ?", TenantStatusActive).Order("id").Pluck("id", &ids).Error
	return ids, err
}

// ListTenants returns the platform tenant catalog in stable identifier order.
// Platform administration callers use this instead of reaching through the
// store's database handle.
func (s *Store) ListTenants() ([]Tenant, error) {
	var rows []Tenant
	err := s.reader().Order("id ASC").Find(&rows).Error
	return rows, err
}

// TenantByID is for platform operations that already know the target tenant.
func (s *Store) TenantByID(id uint) (*Tenant, error) {
	if id == 0 {
		return nil, ErrNotFound
	}
	var tenant Tenant
	if err := s.reader().First(&tenant, id).Error; err != nil {
		return nil, sessionLookupError(err)
	}
	return &tenant, nil
}

// ListTenantMemberships returns only active tenant memberships for login and
// tenant selection. The caller still revalidates the selected membership when
// creating a session.
func (s *Store) ListTenantMemberships(userID uint) ([]TenantMembershipView, error) {
	return listTenantMemberships(s.reader(), userID)
}

func listTenantMemberships(db *gorm.DB, userID uint) ([]TenantMembershipView, error) {
	var rows []TenantMembershipView
	err := db.Table("tenant_memberships AS m").Select(`
		m.tenant_id AS tenant_id, t.slug AS slug, t.name AS name,
		t.status AS tenant_state, m.role AS role, m.status AS status, m.version AS version`).
		Joins("JOIN tenants AS t ON t.id = m.tenant_id").
		Joins("JOIN users AS u ON u.id = m.user_id").
		Where("m.user_id = ? AND m.status = ? AND t.status = ? AND u.login_status = ?", userID, MembershipStatusActive, TenantStatusActive, LocalAccountActive).
		Order("m.tenant_id").Scan(&rows).Error
	return rows, err
}

func (s *Store) tenantMembership(userID, tenantID uint) (TenantMembershipView, error) {
	return tenantMembershipInDB(s.reader(), userID, tenantID)
}

func tenantMembershipInDB(db *gorm.DB, userID, tenantID uint) (TenantMembershipView, error) {
	var row TenantMembershipView
	err := db.Table("tenant_memberships AS m").Select(`
		m.tenant_id AS tenant_id, t.slug AS slug, t.name AS name,
		t.status AS tenant_state, m.role AS role, m.status AS status, m.version AS version`).
		Joins("JOIN tenants AS t ON t.id = m.tenant_id").
		Joins("JOIN users AS u ON u.id = m.user_id").
		Where("m.user_id = ? AND m.tenant_id = ? AND u.login_status = ?", userID, tenantID, LocalAccountActive).Scan(&row).Error
	if err != nil {
		return TenantMembershipView{}, err
	}
	if row.TenantID == 0 {
		return TenantMembershipView{}, ErrNotFound
	}
	if row.Status != MembershipStatusActive {
		return TenantMembershipView{}, ErrTenantMembershipInactive
	}
	if row.TenantState != TenantStatusActive {
		return TenantMembershipView{}, ErrTenantSuspended
	}
	return row, nil
}

// TenantMembershipForUser is the authoritative membership read used by the
// authentication layer when rebuilding a Principal from a session.
func (s *Store) TenantMembershipForUser(userID, tenantID uint) (TenantMembershipView, error) {
	return s.tenantMembership(userID, tenantID)
}

var (
	ErrTenantContextRequired    = errors.New("tenant context required")
	ErrTenantLogScopeTooLarge   = errors.New("tenant log scope exceeds the bounded query limit")
	ErrTenantMembershipRequired = errors.New("tenant membership required")
	ErrTenantMembershipInactive = errors.New("tenant membership inactive")
	ErrTenantSuspended          = errors.New("tenant suspended")
	ErrTenantSwitchRequired     = errors.New("tenant switch required")
	ErrTenantMemberExists       = errors.New("tenant member already exists")
	ErrTenantLastAdmin          = errors.New("tenant must retain an administrator")
	ErrTenantRecoveryAdmin      = errors.New("the local recovery administrator must retain access to the default tenant")
)

func normalizeTenantSlug(value string) string { return strings.ToLower(strings.TrimSpace(value)) }

// TenantMemberView is the management read model for a tenant membership.
type TenantMemberView struct {
	UserID    uint      `json:"user_id"`
	Username  string    `json:"username"`
	Role      string    `json:"role"`
	Status    string    `json:"status"`
	Version   uint64    `json:"version"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *Store) ListTenantMembers(tenantID uint) ([]TenantMemberView, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var rows []TenantMemberView
	err := s.reader().Table("tenant_memberships AS m").Select(`m.user_id, u.username, m.role, m.status, m.version, m.created_at`).
		Joins("JOIN users AS u ON u.id = m.user_id").Where("m.tenant_id = ?", tenantID).
		Order("u.username ASC, m.user_id ASC").Scan(&rows).Error
	return rows, err
}

func (s *Store) UpdateTenantMember(tenantID, userID uint, role, status string, actor uint) (TenantMemberView, error) {
	if tenantID == 0 || userID == 0 || (!validTenantRole(role) && role != "") || (status != "" && status != MembershipStatusActive && status != MembershipStatusSuspended && status != MembershipStatusLocked) {
		return TenantMemberView{}, errors.New("invalid tenant member update")
	}
	var out TenantMemberView
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var membership TenantMembership
		if err := tx.Where("tenant_id = ? AND user_id = ?", tenantID, userID).First(&membership).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		newRole, newStatus := membership.Role, membership.Status
		if role != "" {
			newRole = role
		}
		if status != "" {
			newStatus = status
		}
		var user User
		if err := tx.First(&user, userID).Error; err != nil {
			return err
		}
		if membership.Role == TenantRoleAdmin && membership.Status == MembershipStatusActive && user.LoginStatus == LocalAccountActive && (newRole != TenantRoleAdmin || newStatus != MembershipStatusActive) {
			var admins int64
			if err := activeTenantAdmins(tx).Where("m.tenant_id = ?", tenantID).Count(&admins).Error; err != nil {
				return err
			}
			if admins <= 1 {
				return ErrTenantLastAdmin
			}
		}
		if user.LocalAdmin && user.Role == "admin" && user.LoginTenantID == 0 && (newRole != TenantRoleAdmin || newStatus != MembershipStatusActive) {
			var tenant Tenant
			if err := tx.Select("slug").First(&tenant, tenantID).Error; err != nil {
				return sessionLookupError(err)
			}
			if tenant.Slug == defaultTenantSlug {
				return ErrTenantRecoveryAdmin
			}
		}
		membership.Role, membership.Status, membership.Version = newRole, newStatus, membership.Version+1
		if err := tx.Model(&TenantMembership{}).Where("id = ?", membership.ID).Updates(map[string]any{"role": newRole, "status": newStatus, "version": membership.Version, "updated_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
		// Membership changes revoke all sessions bound to this tenant. A later
		// login or explicit tenant switch receives the new role/version.
		if err := tx.Where("user_id = ? AND active_tenant_id = ?", userID, tenantID).Delete(&ManagementSession{}).Error; err != nil {
			return err
		}
		out = TenantMemberView{UserID: user.ID, Username: user.Username, Role: newRole, Status: newStatus, Version: membership.Version, CreatedAt: membership.CreatedAt}
		return appendAuditEventTx(tx, &AuditEvent{TenantID: tenantID, ActorTenantID: tenantID, ActorUserID: actor, Action: "membership.update", ResourceType: "user", ResourceID: fmt.Sprint(userID), ResultCode: "OK", Details: auditDetails(map[string]any{"role": role, "status": status, "version": out.Version})})
	})
	if err != nil {
		return TenantMemberView{}, err
	}
	s.publishManagementSession(fmt.Sprint(userID), "membership-changed")
	return out, nil
}

func validTenantRole(role string) bool {
	return role == TenantRoleViewer || role == TenantRoleOperator || role == TenantRoleAdmin
}

// CreateTenant creates an active tenant with a unique normalized slug and
// optionally installs the creating administrator as its first member.
func (s *Store) CreateTenant(slug, name string, ownerUserID, actor uint) (*Tenant, error) {
	return s.createTenant(slug, name, ownerUserID, actor, nil)
}

func (s *Store) createTenant(slug, name string, ownerUserID, actor uint, platformEvent *AuditEvent) (*Tenant, error) {
	slug = normalizeTenantSlug(slug)
	name = strings.TrimSpace(name)
	if slug == "" || name == "" {
		return nil, errors.New("tenant slug and name are required")
	}
	var out Tenant
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("slug = ?", slug).First(&Tenant{}).Error; err == nil {
			return ErrTenantMemberExists
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if ownerUserID != 0 {
			var owner User
			if err := tx.Select("id").Where("login_status = ?", LocalAccountActive).First(&owner, ownerUserID).Error; err != nil {
				return sessionLookupError(err)
			}
		}
		out = Tenant{Slug: slug, Name: name, Status: TenantStatusActive}
		if err := tx.Create(&out).Error; err != nil {
			return err
		}
		if tx.Migrator().HasTable(&TenantQuotaPolicy{}) {
			if err := initializeTenantQuotaPoliciesTx(tx, out.ID); err != nil {
				return err
			}
		}
		if ownerUserID != 0 {
			if err := tx.Create(&TenantMembership{TenantID: out.ID, UserID: ownerUserID, Role: TenantRoleAdmin, Status: MembershipStatusActive, Version: 1}).Error; err != nil {
				return err
			}
		}
		event := AuditEvent{TenantID: out.ID, ActorUserID: actor, Action: "tenant.create", ResourceType: "tenant", ResourceID: fmt.Sprint(out.ID), ResultCode: "OK", Details: auditDetails(map[string]any{"slug": slug})}
		if platformEvent != nil {
			event.ActorTenantID, event.PrincipalKind = platformEvent.ActorTenantID, platformEvent.PrincipalKind
		}
		if err := appendAuditEventTx(tx, &event); err != nil {
			return errors.Join(ErrAuditWriteFailed, err)
		}
		return appendTenantPlatformAuditTx(tx, platformEvent, out.ID, "platform.tenant.create", event.Details)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *Store) UpdateTenantStatus(tenantID uint, status string, actor uint) error {
	return s.updateTenantStatus(tenantID, status, actor, nil)
}

func (s *Store) updateTenantStatus(tenantID uint, status string, actor uint, platformEvent *AuditEvent) error {
	if tenantID == 0 || (status != TenantStatusActive && status != TenantStatusSuspended && status != TenantStatusDeleting) {
		return errors.New("invalid tenant status")
	}
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&Tenant{}).Where("id = ?", tenantID).Updates(map[string]any{"status": status, "updated_at": time.Now().UTC()})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrNotFound
		}
		if status != TenantStatusActive {
			if err := tx.Where("active_tenant_id = ?", tenantID).Delete(&ManagementSession{}).Error; err != nil {
				return err
			}
		}
		event := AuditEvent{TenantID: tenantID, ActorTenantID: tenantID, ActorUserID: actor, Action: "tenant.status", ResourceType: "tenant", ResourceID: fmt.Sprint(tenantID), ResultCode: "OK", Details: auditDetails(map[string]any{"status": status})}
		if platformEvent != nil {
			event.ActorTenantID, event.PrincipalKind = platformEvent.ActorTenantID, platformEvent.PrincipalKind
		}
		if err := appendAuditEventTx(tx, &event); err != nil {
			return errors.Join(ErrAuditWriteFailed, err)
		}
		return appendTenantPlatformAuditTx(tx, platformEvent, tenantID, "platform.tenant.status", event.Details)
	})
	if err == nil && status != TenantStatusActive {
		s.publishManagementSession(fmt.Sprint(tenantID), "tenant-disabled")
	}
	return err
}
