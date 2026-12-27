package store

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/auth"
)

func TestPlatformTokenLifecycle(t *testing.T) {
	s := newTestStore(t)
	if _, _, _, err := s.EnsureAdmin("admin", "aiseed-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	var admin User
	if err := s.db.Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreatePlatformToken(admin.ID, "bad", "admin", nil); err == nil {
		t.Fatal("an unknown scope was accepted")
	}
	full, row, err := s.CreatePlatformToken(admin.ID, "ci", PlatformTokenRead, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(full, "gwp_") || len(full) != 47 || row.Prefix != full[:12] || strings.Contains(row.Hash, full) || row.Hash == "" {
		t.Fatalf("token %q row %+v", full, row)
	}
	got, user, ok := s.VerifyPlatformToken(full)
	if !ok || got.ID != row.ID || got.Scope != PlatformTokenRead || user.Username != "admin" || got.LastUsedAt == nil {
		t.Fatalf("verify = %+v %+v %v", got, user, ok)
	}
	// last_used_at is written at most once a minute.
	first := *got.LastUsedAt
	again, _, _ := s.VerifyPlatformToken(full)
	if again.LastUsedAt == nil || !again.LastUsedAt.Equal(first) {
		t.Fatalf("last used moved within the minute: %v -> %v", first, again.LastUsedAt)
	}
	for _, bad := range []string{"", "gw-" + full[4:], full + "x", full[:len(full)-1]} {
		if _, _, ok := s.VerifyPlatformToken(bad); ok {
			t.Fatalf("%q verified", bad)
		}
	}

	past := time.Now().Add(-time.Minute)
	expired, _, err := s.CreatePlatformToken(admin.ID, "old", PlatformTokenWrite, &past)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.VerifyPlatformToken(expired); ok {
		t.Fatal("an expired token verified")
	}
	rows, err := s.ListPlatformTokens(admin.ID)
	if err != nil || len(rows) != 2 || rows[0].Name != "old" {
		t.Fatalf("list = %+v %v", rows, err)
	}
	if others, _ := s.ListPlatformTokens(admin.ID + 1); len(others) != 0 {
		t.Fatalf("another user sees %d tokens", len(others))
	}
	if _, err := s.DeletePlatformToken(admin.ID+1, row.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another user's revoke = %v", err)
	}
	if _, err := s.DeletePlatformToken(admin.ID, row.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.VerifyPlatformToken(full); ok {
		t.Fatal("a revoked token verified")
	}

	// A token acts with its user as they are: a role changed or a user
	// deleted outside the store is picked up once the cached check lapses.
	full, _, _ = s.CreatePlatformToken(admin.ID, "role", PlatformTokenWrite, nil)
	if _, user, ok := s.VerifyPlatformToken(full); !ok || user.Role != "admin" {
		t.Fatalf("before the role change: %+v %v", user, ok)
	}
	if err := s.db.Model(&User{}).Where("id = ?", admin.ID).Update("role", "user").Error; err != nil {
		t.Fatal(err)
	}
	if _, user, _ := s.VerifyPlatformToken(full); user.Role != "admin" {
		t.Fatalf("a cached check re-read the user: %+v", user)
	}
	s.platformTokens.forget(auth.HashPlatformToken(full))
	if _, user, ok := s.VerifyPlatformToken(full); !ok || user.Role != "user" {
		t.Fatalf("after the role change: %+v %v", user, ok)
	}
	if err := s.db.Delete(&User{}, admin.ID).Error; err != nil {
		t.Fatal(err)
	}
	s.platformTokens.forget(auth.HashPlatformToken(full))
	if _, _, ok := s.VerifyPlatformToken(full); ok {
		t.Fatal("a deleted user's token verified")
	}
}

func TestPlatformTokenCreationRequiresOneActiveTenantMembership(t *testing.T) {
	s := newTestStore(t)
	user := User{Username: "unassigned-token-owner", PasswordHash: "x", Role: "user"}
	if err := s.DB().Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	if raw, row, err := s.CreatePlatformToken(user.ID, "unassigned", PlatformTokenRead, nil); !errors.Is(err, ErrTenantMembershipRequired) || raw != "" || row != nil {
		t.Fatalf("unassigned user received a platform token: row=%+v err=%v", row, err)
	}
	if raw, row, err := s.CreatePlatformTokenForTenant(user.ID, 0, "unscoped", PlatformTokenRead, nil); !errors.Is(err, ErrTenantContextRequired) || raw != "" || row != nil {
		t.Fatalf("zero tenant issued a platform token: row=%+v err=%v", row, err)
	}
	var count int64
	if err := s.DB().Model(&PlatformToken{}).Where("user_id = ?", user.ID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("rejected requests left platform token rows: count=%d err=%v", count, err)
	}
	if err := s.EnsureDefaultMembership(&user); err != nil {
		t.Fatal(err)
	}
	if raw, row, err := s.CreatePlatformToken(user.ID, "scoped", PlatformTokenRead, nil); err != nil || row == nil || row.TenantID == 0 || raw == "" {
		t.Fatalf("active tenant membership could not issue a scoped token: row=%+v err=%v", row, err)
	}
	other := Tenant{Slug: "second-token-tenant", Name: "Second", Status: TenantStatusActive}
	if err := s.DB().Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DB().Create(&TenantMembership{TenantID: other.ID, UserID: user.ID, Role: TenantRoleViewer, Status: MembershipStatusActive, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if raw, row, err := s.CreatePlatformToken(user.ID, "ambiguous", PlatformTokenRead, nil); !errors.Is(err, ErrTenantContextRequired) || raw != "" || row != nil {
		t.Fatalf("multiple memberships were implicitly selected: row=%+v err=%v", row, err)
	}
}

func TestPlatformTokenRenewalPreservesOriginalCredentialAndScope(t *testing.T) {
	s := newTestStore(t)
	t.Cleanup(func() { _ = s.Close() })
	if _, _, _, err := s.EnsureAdmin("admin", "aiseed-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	var admin User
	if err := s.db.Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(2 * time.Hour)
	full, row, err := s.CreatePlatformToken(admin.ID, "renewable", PlatformTokenWrite, &old)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.VerifyPlatformToken(full); !ok {
		t.Fatal("original token did not verify")
	}

	if err := s.RenewPlatformToken(admin.ID+1, row.ID, now.Add(24*time.Hour), false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another user's renewal = %v", err)
	}
	if err := s.RenewPlatformToken(admin.ID, row.ID, now.Add(24*time.Hour), true); !errors.Is(err, ErrPlatformTokenExpiryState) {
		t.Fatalf("active token accepted expired confirmation: %v", err)
	}
	_, maximum := TokenExpiryBounds(now)
	if err := s.RenewPlatformToken(admin.ID, row.ID, maximum.Add(time.Second), false); !errors.Is(err, ErrPlatformTokenExpiryInvalid) {
		t.Fatalf("out-of-range renewal = %v", err)
	}
	if err := s.RenewPlatformToken(admin.ID, row.ID, old, false); !errors.Is(err, ErrPlatformTokenExpiryInvalid) {
		t.Fatalf("unchanged deadline renewal = %v", err)
	}

	next := now.Add(24 * time.Hour)
	if err := s.RenewPlatformToken(admin.ID, row.ID, next, false); err != nil {
		t.Fatal(err)
	}
	var renewed PlatformToken
	if err := s.db.First(&renewed, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if renewed.Hash != row.Hash || renewed.Prefix != row.Prefix || renewed.Scope != row.Scope || renewed.Name != row.Name || renewed.ExpiresAt == nil || !renewed.ExpiresAt.Equal(next) {
		t.Fatalf("renewal changed token identity or binding: before=%+v after=%+v", *row, renewed)
	}
	if cached, _, ok := s.VerifyPlatformToken(full); !ok || cached.ExpiresAt == nil || !cached.ExpiresAt.Equal(next) {
		t.Fatal("renewal did not invalidate the cached deadline")
	}

	if err := s.db.Model(&PlatformToken{}).Where("id = ?", row.ID).Update("expires_at", now.Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	s.platformTokens.forget(row.Hash)
	if _, _, ok := s.VerifyPlatformToken(full); ok {
		t.Fatal("expired token authenticated")
	}
	if err := s.RenewPlatformToken(admin.ID, row.ID, next.Add(time.Hour), false); !errors.Is(err, ErrPlatformTokenExpiryState) {
		t.Fatalf("expired token renewed without confirmation: %v", err)
	}
	if err := s.RenewPlatformToken(admin.ID, row.ID, next.Add(time.Hour), true); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.VerifyPlatformToken(full); !ok {
		t.Fatal("the original secret did not recover after confirmed renewal")
	}

	permanent, permanentRow, err := s.CreatePlatformToken(admin.ID, "permanent", PlatformTokenRead, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RenewPlatformToken(admin.ID, permanentRow.ID, now.Add(time.Hour), false); !errors.Is(err, ErrPlatformTokenExpiryState) {
		t.Fatalf("permanent token renewal = %v", err)
	}
	if _, _, ok := s.VerifyPlatformToken(permanent); !ok {
		t.Fatal("permanent token was unexpectedly invalidated")
	}
}

func TestPlatformTokenRenewalSerializesAndRollsBack(t *testing.T) {
	s := newTestStore(t)
	t.Cleanup(func() { _ = s.Close() })
	createCredentialOwner(t, s, 1)
	old := time.Now().UTC().Add(time.Hour)
	_, row, err := s.CreatePlatformToken(1, "concurrent", PlatformTokenRead, &old)
	if err != nil {
		t.Fatal(err)
	}
	short, long := old.Add(time.Hour), old.Add(2*time.Hour)
	result := make(chan error, 1)
	go func() { result <- s.RenewPlatformToken(1, row.ID, short, false) }()
	longErr, shortErr := s.RenewPlatformToken(1, row.ID, long, false), <-result
	if longErr != nil || (shortErr != nil && !errors.Is(shortErr, ErrPlatformTokenExpiryInvalid)) {
		t.Fatalf("concurrent renewals: short=%v long=%v", shortErr, longErr)
	}
	var current PlatformToken
	if err := s.db.First(&current, row.ID).Error; err != nil || current.ExpiresAt == nil || !current.ExpiresAt.Equal(long) {
		t.Fatalf("longer deadline lost: %v", err)
	}
	want := errors.New("injected renewal failure")
	if err := s.db.Callback().Update().After("gorm:update").Register("fail_platform_token_renewal", func(tx *gorm.DB) {
		if tx.Statement.Table == "platform_tokens" {
			tx.AddError(want)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.RenewPlatformToken(1, row.ID, long.Add(time.Hour), false); !errors.Is(err, want) {
		t.Fatalf("failed renewal = %v", err)
	}
	if err := s.db.Callback().Update().Remove("fail_platform_token_renewal"); err != nil {
		t.Fatal(err)
	}
	if err := s.db.First(&current, row.ID).Error; err != nil || !current.ExpiresAt.Equal(long) {
		t.Fatal("failed renewal persisted its deadline")
	}
	generation := s.platformTokens.snapshot()
	if err := s.RenewPlatformToken(1, row.ID, long.Add(time.Hour), false); err != nil {
		t.Fatal(err)
	}
	s.platformTokens.remember(generation, row.Hash, verifiedPlatformToken{token: *row, until: long})
	if _, ok := s.platformTokens.lookup(row.Hash, time.Now()); ok {
		t.Fatal("a verifier racing renewal cached the old deadline")
	}
	go func() { result <- s.RenewPlatformToken(1, row.ID, long.Add(2*time.Hour), false) }()
	_, revokeErr := s.DeletePlatformToken(1, row.ID)
	renewErr := <-result
	if revokeErr != nil || (renewErr != nil && !errors.Is(renewErr, ErrNotFound)) {
		t.Fatalf("concurrent revoke: revoke=%v renew=%v", revokeErr, renewErr)
	}
	if err := s.RenewPlatformToken(1, row.ID, long.Add(3*time.Hour), true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked token restored: %v", err)
	}
}

// A revoke that lands while another request is reading the token must win:
// the read may not put the revoked token back into the cache.
func TestPlatformTokenRevokeRacingAVerifyIsNotCached(t *testing.T) {
	s := newTestStore(t)
	createCredentialOwner(t, s, 1)
	full, row, err := s.CreatePlatformToken(1, "race", PlatformTokenRead, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash := auth.HashPlatformToken(full)
	generation := s.platformTokens.snapshot() // a verifier starts reading
	if _, err := s.DeletePlatformToken(1, row.ID); err != nil {
		t.Fatal(err)
	}
	s.platformTokens.remember(generation, hash, verifiedPlatformToken{token: *row, until: time.Now().Add(time.Hour)})
	if _, ok := s.platformTokens.lookup(hash, time.Now()); ok {
		t.Fatal("a read that raced the revoke was cached")
	}
	if _, _, ok := s.VerifyPlatformToken(full); ok {
		t.Fatal("a revoked token verified")
	}
}

func TestPlatformTokensMigration(t *testing.T) {
	open := func(name string) *gorm.DB {
		db, err := gorm.Open(sqlite.Open("file:"+name+"?mode=memory&cache=shared"), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
			t.Fatal(err)
		}
		return db
	}
	m := migrationByVersion(t, 137)
	db := open("platform-tokens")
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"UserID", "Name", "Prefix", "Hash", "Scope", "ExpiresAt", "LastUsedAt", "CreatedAt"} {
		if !db.Migrator().HasColumn(&PlatformToken{}, column) {
			t.Fatalf("platform_tokens lacks %s", column)
		}
	}
	if !db.Migrator().HasIndex(&PlatformToken{}, "Hash") {
		t.Fatal("platform_tokens.hash is not indexed")
	}
	var marker SchemaMigration
	if err := db.First(&marker, 137).Error; err != nil || marker.Name != "platform_tokens" {
		t.Fatalf("marker = %+v err=%v", marker, err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("not idempotent: %v", err)
	}

	rollback := open("platform-tokens-rollback")
	want := errors.New("injected platform_tokens failure")
	failing := migration{Version: m.Version, Name: m.Name, Apply: func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return want
	}}
	if err := applyMigration(rollback, failing); !errors.Is(err, want) {
		t.Fatalf("error = %v", err)
	}
	if rollback.Migrator().HasTable(&PlatformToken{}) {
		t.Fatal("the table survived the failed migration")
	}
	if err := migrateDB(rollback, []migration{m}); err != nil || !rollback.Migrator().HasTable(&PlatformToken{}) {
		t.Fatalf("restart after rollback: err=%v", err)
	}
}

// Revoking a token announces it after the delete commits, so open streams
// re-check at once; a revoke that finds nothing or fails announces nothing.
func TestPlatformTokenRevokePublishesOnlyOnSuccess(t *testing.T) {
	s := newTestStore(t)
	createCredentialOwner(t, s, 1)
	_, row, err := s.CreatePlatformToken(1, "stream", PlatformTokenRead, nil)
	if err != nil {
		t.Fatal(err)
	}
	sub := s.Bus.Subscribe(4, "management-session")
	defer sub.Close()
	noEvent := func(what string) {
		t.Helper()
		select {
		case event := <-sub.C():
			t.Fatalf("%s published %+v", what, event)
		default:
		}
	}

	if _, err := s.DeletePlatformToken(2, row.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another user's revoke = %v", err)
	}
	if _, err := s.DeletePlatformToken(1, row.ID+100); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown token revoke = %v", err)
	}
	noEvent("a revoke of nothing")

	want := errors.New("injected platform token delete failure")
	if err := s.db.Callback().Delete().Before("gorm:delete").Register("fail_platform_token_delete", func(tx *gorm.DB) {
		if tx.Statement.Table == "platform_tokens" {
			tx.AddError(want)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeletePlatformToken(1, row.ID); !errors.Is(err, want) {
		t.Fatalf("failing revoke = %v", err)
	}
	noEvent("a failed revoke")
	if err := s.db.Callback().Delete().Remove("fail_platform_token_delete"); err != nil {
		t.Fatal(err)
	}

	if _, err := s.DeletePlatformToken(1, row.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-sub.C():
		if event.Key != strconv.FormatUint(uint64(row.ID), 10) || event.Reason != "platform-token-revoked" {
			t.Fatalf("event=%+v", event)
		}
	default:
		t.Fatal("a successful revoke published nothing")
	}
	noEvent("one revoke")
}
