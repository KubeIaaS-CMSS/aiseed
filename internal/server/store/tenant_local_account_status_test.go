package store

import (
	"errors"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/auth"
)

func TestLocalAccountStatusRevokesAcrossMembershipsAndRollsBackOnAuditFailure(t *testing.T) {
	s, admin := sessionTestStore(t)
	if err := s.db.AutoMigrate(&PlatformToken{}, &AuditEvent{}); err != nil {
		t.Fatal(err)
	}
	home, err := s.DefaultTenant()
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateTenant("other", "Other", admin.ID, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	actor := auth.Principal{UserID: admin.ID, TenantID: home.ID, MembershipVersion: 1,
		TenantRole: auth.TenantRoleAdmin, CredentialKind: "management_session"}
	const password = "cloud glass northern field"
	row, err := s.CreateTenantLocalAccount(actor, "local-viewer", password, TenantRoleViewer, "create-account")
	if err != nil {
		t.Fatal(err)
	}
	// Represent an explicitly linked membership independently of account state.
	if err := s.db.Create(&TenantMembership{TenantID: other.ID, UserID: row.UserID, Role: TenantRoleAdmin, Status: MembershipStatusActive, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	account, err := s.AuthenticateTenantLocalUser(home.Slug, row.Username, password)
	if err != nil {
		t.Fatal(err)
	}
	var sessions []string
	for _, tenantID := range []uint{home.ID, other.ID, 0} {
		_, session, err := s.CreateManagementSessionForTenant(account, tenantID, 0, time.Hour, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, session.TokenHash)
	}
	token, _, err := s.CreatePlatformTokenForTenant(account.ID, other.ID, "other", PlatformTokenRead, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CheckPlatformToken(token); err != nil {
		t.Fatalf("initialize verification cache: %v", err)
	}
	event := AuditEvent{ActorUserID: admin.ID, ActorTenantID: home.ID, PrincipalKind: "platform_capability", Reason: "test account governance", CorrelationID: t.Name()}
	if err := s.UpdatePlatformTenantLocalAccountStatus(other.ID, row.UserID, LocalAccountLocked, event); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign login namespace returned %v", err)
	}
	if err := s.UpdatePlatformTenantLocalAccountStatus(home.ID, admin.ID, LocalAccountLocked, event); !errors.Is(err, ErrNotFound) {
		t.Fatalf("platform recovery administrator was targeted: %v", err)
	}
	if _, err := s.UpdateTenantMember(other.ID, admin.ID, TenantRoleViewer, "", admin.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdatePlatformTenantLocalAccountStatus(home.ID, row.UserID, LocalAccountLocked, event); !errors.Is(err, ErrTenantLastAdmin) {
		t.Fatalf("locking the only admin of a linked tenant: %v", err)
	}
	if _, err := s.UpdateTenantMember(other.ID, admin.ID, TenantRoleAdmin, "", admin.ID); err != nil {
		t.Fatal(err)
	}
	injected := errors.New("account status audit failure")
	const hook = "test:fail_account_status_audit"
	if err := s.db.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
		if audit, ok := tx.Statement.Dest.(*AuditEvent); ok && audit.Action == "platform.account.status" {
			tx.AddError(injected)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdatePlatformTenantLocalAccountStatus(home.ID, row.UserID, LocalAccountLocked, event); !errors.Is(err, ErrAuditWriteFailed) || !errors.Is(err, injected) {
		t.Fatalf("audit write error: %v", err)
	}
	if err := s.db.Callback().Create().Remove(hook); err != nil {
		t.Fatal(err)
	}
	for _, hash := range sessions {
		if _, _, err := s.ManagementSessionByHash(hash); err != nil {
			t.Fatalf("failed audit revoked a session: %v", err)
		}
	}
	if _, _, err := s.CheckPlatformToken(token); err != nil {
		t.Fatalf("failed audit revoked the platform token: %v", err)
	}
	for _, state := range []string{LocalAccountLocked, LocalAccountSuspended, LocalAccountActive} {
		if err := s.UpdatePlatformTenantLocalAccountStatus(home.ID, row.UserID, state, event); err != nil {
			t.Fatalf("update to %s: %v", state, err)
		}
		for _, hash := range sessions {
			if _, _, err := s.ManagementSessionByHash(hash); !errors.Is(err, ErrNotFound) {
				t.Errorf("%s account old session: %v", state, err)
			}
		}
		if _, _, err := s.CheckPlatformToken(token); !errors.Is(err, ErrInvalidPlatformToken) {
			t.Errorf("%s account cached token: %v", state, err)
		}
		if _, err := s.AuthenticateTenantLocalUser(home.Slug, row.Username, password); state == LocalAccountActive && err != nil || state != LocalAccountActive && !errors.Is(err, ErrNotFound) {
			t.Errorf("%s account sign-in: %v", state, err)
		}
	}
	for _, tenantID := range []uint{home.ID, other.ID} {
		membership, err := s.TenantMembershipForUser(row.UserID, tenantID)
		if err != nil || membership.Version != 4 || membership.Status != MembershipStatusActive {
			t.Fatalf("restore changed membership or reused old version: %+v, err=%v", membership, err)
		}
	}
	if _, _, err := s.CreateManagementSession(account, time.Hour, time.Hour); err != nil {
		t.Fatalf("restored account cannot obtain a new session: %v", err)
	}
	if err := s.VerifyAuditChain(); err != nil {
		t.Fatal(err)
	}
}

func TestLocalAccountStatusMigrationRollsBackAndRetainsExistingLogin(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(t.TempDir()+"/accounts.db"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	if err := db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT, password_hash TEXT)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO users VALUES (1, 'existing-account', 'unchanged-hash')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	m := migrationByName(t, "local_account_login_status")
	injected := errors.New("failed before updating the schema marker")
	failed := m
	failed.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return injected
	}
	if err := migrateDB(db, []migration{failed}); !errors.Is(err, injected) {
		t.Fatalf("failed migration returned %v", err)
	}
	var markers int64
	if err := db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers).Error; err != nil || markers != 0 || db.Migrator().HasColumn(&User{}, "LoginStatus") {
		t.Fatalf("migration did not roll back: markers=%d err=%v", markers, err)
	}
	for range 2 {
		if err := migrateDB(db, []migration{m}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Model(&SchemaMigration{}).Where("version = ? AND name = ?", m.Version, m.Name).Count(&markers).Error; err != nil || markers != 1 {
		t.Fatalf("expected one committed marker: %d %v", markers, err)
	}
	var account User
	if err := db.First(&account, 1).Error; err != nil || account.LoginStatus != LocalAccountActive || account.PasswordHash != "unchanged-hash" {
		t.Fatalf("migration changed the existing local credential or did not activate it: %v", err)
	}
}
