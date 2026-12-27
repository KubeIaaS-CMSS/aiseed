package store

import (
	"errors"
	"testing"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/auth"
)

func TestTenantLocalAccountCreationRollsBackWhenAuditFails(t *testing.T) {
	s, admin := sessionTestStore(t)
	if err := migrateAuditEvents(s.db); err != nil {
		t.Fatal(err)
	}
	actor := auth.Principal{UserID: admin.ID, TenantID: 1, MembershipVersion: 1,
		TenantRole: auth.TenantRoleAdmin, CredentialKind: "management_session"}
	injected := errors.New("injected account audit failure")
	if err := s.db.Callback().Create().Before("gorm:create").Register("test:fail_local_account_audit", func(tx *gorm.DB) {
		if event, ok := tx.Statement.Dest.(*AuditEvent); ok && event.Action == "account.create" {
			tx.AddError(injected)
		}
	}); err != nil {
		t.Fatal(err)
	}
	const username = "temporary-analyst"
	if _, err := s.CreateTenantLocalAccount(actor, username, "cloud glass northern field", TenantRoleViewer, "test-account"); !errors.Is(err, ErrAuditWriteFailed) || !errors.Is(err, injected) {
		t.Fatalf("account creation error=%v", err)
	}
	for _, model := range []any{&User{}, &TenantMembership{}} {
		var count int64
		if err := s.db.Model(model).Count(&count).Error; err != nil || count != 1 {
			t.Errorf("failed creation changed %T rows to %d: %v", model, count, err)
		}
	}
}
