package store

import (
	"errors"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"gorm.io/gorm"
)

func TestTenantInvitationRequiresConsentAndCurrentAuthority(t *testing.T) {
	s, admin := sessionTestStore(t)
	for _, apply := range []func(*gorm.DB) error{migrateAuditEvents, migrateTenantInvitations} {
		if err := apply(s.db); err != nil {
			t.Fatal(err)
		}
	}
	_, sourceAdmin := createTestManagementSession(t, s, admin)
	actor := auth.Principal{UserID: admin.ID, TenantID: sourceAdmin.ActiveTenantID,
		MembershipVersion: sourceAdmin.MembershipVersion, TenantRole: TenantRoleAdmin, CredentialKind: "management_session"}
	createSourceAccount := func(name, role string) *User {
		t.Helper()
		member, err := s.CreateTenantLocalAccount(actor, name, "cloud glass northern field", role, "test")
		if err != nil {
			t.Fatal(err)
		}
		var user User
		if err := s.db.First(&user, member.UserID).Error; err != nil {
			t.Fatal(err)
		}
		return &user
	}
	recip := createSourceAccount("recipient", TenantRoleViewer)
	stale := createSourceAccount("issuer", TenantRoleViewer)
	_, recipient := createTestManagementSession(t, s, recip)

	target, err := s.CreateTenant("invitations", "Invitations", admin.ID, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, targetAdmin, err := s.CreateManagementSessionForTenant(admin, target.ID, 1, time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	issue := func(session string, userID uint) (TenantInvitation, string) {
		t.Helper()
		invite, token, err := s.IssueTenantInvitation(session, userID, TenantRoleViewer, "test")
		if err != nil || invite.ID == 0 || token == "" {
			t.Fatalf("issue invitation: id=%d err=%v", invite.ID, err)
		}
		return invite, token
	}
	checkAccept := func(session, token string, want error) {
		t.Helper()
		if _, err := s.AcceptTenantInvitation(session, token, "test"); !errors.Is(err, want) {
			t.Fatalf("accept invitation: %v, want %v", err, want)
		}
	}
	if _, _, err := s.IssueTenantInvitation(recipient.TokenHash, admin.ID, TenantRoleViewer, "test"); !errors.Is(err, ErrTenantMembershipInactive) {
		t.Fatalf("viewer issued invite: %v", err)
	}
	// Issuance deliberately cannot be used to tell whether an account exists.
	_, _ = issue(targetAdmin.TokenHash, stale.ID+100000)
	invite, token := issue(targetAdmin.TokenHash, recipient.UserID)
	if invite.TokenHash != HashToken(token) || invite.TokenHash == token || invite.TenantID != target.ID {
		t.Fatal("invitation did not persist its bound tenant and token digest")
	}
	if _, err := s.TenantMembershipForUser(recipient.UserID, target.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("issuer created membership without consent: %v", err)
	}
	checkAccept(sourceAdmin.TokenHash, token, ErrNotFound)
	if err := s.RevokeTenantInvitation(sourceAdmin.TokenHash, invite.ID, "test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another tenant revoked invitation: %v", err)
	}
	expired, expiredToken := issue(targetAdmin.TokenHash, recipient.UserID)
	if err := s.db.Model(&expired).Update("expires_at", time.Now().UTC().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	checkAccept(recipient.TokenHash, expiredToken, ErrNotFound)
	revoked, revokedToken := issue(targetAdmin.TokenHash, recipient.UserID)
	if err := s.RevokeTenantInvitation(targetAdmin.TokenHash, revoked.ID, "test"); err != nil {
		t.Fatal(err)
	}
	checkAccept(recipient.TokenHash, revokedToken, ErrNotFound)
	if err := s.db.Create(&TenantMembership{TenantID: target.ID, UserID: stale.ID, Role: TenantRoleAdmin,
		Status: MembershipStatusActive, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	_, staleAdmin, err := s.CreateManagementSessionForTenant(stale, target.ID, 1, time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, staleToken := issue(staleAdmin.TokenHash, recipient.UserID)
	if _, err := s.UpdateTenantMember(target.ID, stale.ID, TenantRoleViewer, "", admin.ID); err != nil {
		t.Fatal(err)
	}
	checkAccept(recipient.TokenHash, staleToken, ErrNotFound)

	injected := errors.New("test audit write failure")
	const callback = "test:fail_invitation_accept_audit"
	if err := s.db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if event, ok := tx.Statement.Dest.(*AuditEvent); ok && event.Action == "membership.invitation.accept" {
			tx.AddError(injected)
		}
	}); err != nil {
		t.Fatal(err)
	}
	checkAccept(recipient.TokenHash, token, injected)
	if _, err := s.TenantMembershipForUser(recipient.UserID, target.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("audit failure left a membership: %v", err)
	}
	if err := s.db.Callback().Create().Remove(callback); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := s.AcceptTenantInvitation(recipient.TokenHash, token, "test")
			results <- err
		}()
	}
	var accepted, consumed int
	for range 2 {
		switch err := <-results; {
		case err == nil:
			accepted++
		case errors.Is(err, ErrNotFound):
			consumed++
		default:
			t.Fatalf("concurrent invitation acceptance: %v", err)
		}
	}
	if accepted != 1 || consumed != 1 {
		t.Fatalf("expected one successful acceptance and one consumed invitation, got %d and %d", accepted, consumed)
	}
	checkAccept(recipient.TokenHash, token, ErrNotFound)
	if member, err := s.TenantMembershipForUser(recipient.UserID, target.ID); err != nil || member.Role != TenantRoleViewer || member.Version != 1 {
		t.Fatalf("accepted membership: %+v, %v", member, err)
	}
	if _, session, err := s.ManagementSessionByHash(recipient.TokenHash); err != nil || session.ActiveTenantID != sourceAdmin.ActiveTenantID {
		t.Fatalf("invitation changed the active session tenant: %v", err)
	}
	_, cannotOverwrite := issue(targetAdmin.TokenHash, recipient.UserID)
	checkAccept(recipient.TokenHash, cannotOverwrite, ErrTenantMemberExists)
	if challenge, _, err := s.SwitchManagementSession(recipient.TokenHash, target.ID, 1, time.Hour); err != nil || challenge == "" {
		t.Fatalf("could not switch after accepting: %v", err)
	}
}

func TestTenantInvitationsMigrationRollbackAndIdempotence(t *testing.T) {
	s, _ := sessionTestStore(t)
	if err := s.db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	m := migrationByName(t, "tenant_invitations")
	injected := errors.New("failure before schema marker")
	failed := m
	failed.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return injected
	}
	if err := migrateDB(s.db, []migration{failed}); !errors.Is(err, injected) {
		t.Fatalf("failed migration returned %v", err)
	}
	if s.db.Migrator().HasTable(&TenantInvitation{}) {
		t.Fatal("failed migration left the invitation table")
	}
	for range 2 {
		if err := migrateDB(s.db, []migration{m}); err != nil {
			t.Fatal(err)
		}
	}
	var markers int64
	if err := s.db.Model(&SchemaMigration{}).Where("version = ? AND name = ?", m.Version, m.Name).Count(&markers).Error; err != nil || markers != 1 {
		t.Fatalf("expected one committed migration marker: %d, %v", markers, err)
	}
	first := TenantInvitation{TenantID: 1, RecipientUserID: 2, IssuerUserID: 1, IssuerVersion: 1, Role: TenantRoleViewer, TokenHash: HashToken("test"), ExpiresAt: time.Now().UTC().Add(time.Hour)}
	if err := s.db.Create(&first).Error; err != nil {
		t.Fatal(err)
	}
	first.ID = 0
	if err := s.db.Create(&first).Error; err == nil {
		t.Fatal("schema accepted duplicate token digest")
	}
}
