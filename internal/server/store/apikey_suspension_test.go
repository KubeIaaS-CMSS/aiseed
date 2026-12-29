package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/auth"
)

func TestAPIKeySuspensionMigration(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "previous.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE api_keys (id INTEGER PRIMARY KEY, name TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO api_keys (id, name) VALUES (1, 'existing')").Error; err != nil {
		t.Fatal(err)
	}
	m := migrationByVersion(t, 256)
	injected := errors.New("failure after suspension migration")
	broken := m
	broken.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return injected
	}
	if err := applyMigration(db, broken); !errors.Is(err, injected) {
		t.Fatalf("injected failure: %v", err)
	}
	var count int64
	if err := db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&count).Error; err != nil ||
		count != 0 || db.Migrator().HasColumn(&APIKey{}, "SuspendedAt") {
		t.Fatalf("failed migration left schema or marker: count=%d err=%v", count, err)
	}
	for range 2 {
		if err := migrateDB(db, []migration{m}); err != nil {
			t.Fatal(err)
		}
	}
	var marker SchemaMigration
	if err := db.First(&marker, m.Version).Error; err != nil || marker.Name != "api_key_suspension" {
		t.Fatalf("marker: %+v, %v", marker, err)
	}
	if !db.Migrator().HasIndex(&APIKey{}, "SuspendedAt") {
		t.Fatal("suspension index was not created")
	}
	var row APIKey
	if err := db.First(&row, 1).Error; err != nil || row.SuspendedAt != nil || row.Name != "existing" {
		t.Fatalf("existing row: %+v, %v", row, err)
	}
}

func TestAPIKeySuspensionMigrationWithoutAPIKeys(t *testing.T) {
	empty, err := gorm.Open(sqlite.Open("file:api-key-suspension-empty?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := empty.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := empty.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	m := migrationByVersion(t, 256)
	if err := migrateDB(empty, []migration{m}); err != nil || empty.Migrator().HasTable(&APIKey{}) {
		t.Fatalf("without api_keys: err=%v", err)
	}
}

func TestAPIKeySuspensionPausesOnlyNewAuthentication(t *testing.T) {
	calls := countSlowChecks(t)
	st := openAPIKeyStore(t)
	start := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	now := start
	st.apiKeys.now = func() time.Time { return now }
	dep := scopeTestDeployment(t, st, "suspension-grant")
	createCredentialOwner(t, st, 7)
	full, err := st.CreateScopedAPIKey("limited", 7, APIKeyScope{Restricted: true, DeploymentIDs: []uint{dep}})
	if err != nil {
		t.Fatal(err)
	}
	prefix := auth.PrefixOf(full)
	identity, ok := st.ResolveAPIKey(full)
	if !ok || !identity.Allows(dep) || identity.Allows(dep+1) {
		t.Fatalf("original identity: %+v, valid=%t", identity, ok)
	}
	used := lastUsed(t, st, prefix)
	if used == nil {
		t.Fatal("accepted call did not record last_used")
	}
	sub := st.Bus.Subscribe(8, "apikey")
	defer sub.Close()
	now = start.Add(time.Minute)
	if err := st.SetAPIKeySuspension(prefix, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.ResolveAPIKey(full); ok || st.VerifyAPIKey(full) || calls.Load() != 1 {
		t.Fatal("suspension did not invalidate the hot key cache")
	}
	if after := lastUsed(t, st, prefix); after == nil || !after.Equal(*used) {
		t.Fatalf("rejected suspended key changed last_used: before %v, after %v", used, after)
	}
	scope, err := st.APIKeyScopeByID(identity.KeyID)
	if err != nil || !scope.Allows(dep) || scope.Allows(dep+1) {
		t.Fatalf("suspension affected accepted work's scope: %+v, %v", scope, err)
	}
	keys, err := st.UserAPIKeys(7)
	if err != nil || len(keys) != 1 || keys[0].SuspendedAt == nil || !keys[0].SuspendedAt.Equal(now) {
		t.Fatalf("suspended key: %+v, %v", keys, err)
	}
	select {
	case e := <-sub.C():
		if e.Key != prefix || e.Reason != "suspended" {
			t.Fatalf("suspension event = %+v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("suspension published no change")
	}
	if err := st.SetAPIKeySuspension(prefix, true); err != nil {
		t.Fatal(err)
	}
	keys, err = st.UserAPIKeys(7)
	if err != nil || len(keys) != 1 || !keys[0].SuspendedAt.Equal(now) {
		t.Fatalf("repeat suspension moved the timestamp: %+v, %v", keys, err)
	}
	select {
	case e := <-sub.C():
		t.Fatalf("repeat suspension published %+v", e)
	default:
	}
	now = start.Add(2 * time.Minute)
	if err := st.SetAPIKeySuspension(prefix, false); err != nil {
		t.Fatal(err)
	}
	resumed, ok := st.ResolveAPIKey(full)
	if !ok || resumed.KeyID != identity.KeyID || !resumed.Allows(dep) {
		t.Fatalf("original credential did not resume: %+v, valid=%t", resumed, ok)
	}
	select {
	case e := <-sub.C():
		if e.Key != prefix || e.Reason != "resumed" {
			t.Fatalf("resume event = %+v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("resume published no change")
	}
}

func TestRevokedAPIKeyCannotResume(t *testing.T) {
	st := openAPIKeyStore(t)
	full, err := st.CreateAPIKey("revoked-suspended", 0)
	if err != nil {
		t.Fatal(err)
	}
	prefix := auth.PrefixOf(full)
	if err := st.SetAPIKeySuspension(prefix, true); err != nil {
		t.Fatal(err)
	}
	if err := st.RevokeAPIKey(prefix); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAPIKeySuspension(prefix, false); !errors.Is(err, ErrAPIKeySuspensionState) {
		t.Fatalf("revoked key resumed: %v", err)
	}
	if st.VerifyAPIKey(full) {
		t.Fatal("revoked key authenticated")
	}
	keys, err := st.ListAPIKeys()
	if err != nil || len(keys) != 1 || keys[0].RevokedAt == nil || keys[0].SuspendedAt == nil {
		t.Fatalf("revocation lost suspension history: %+v, %v", keys, err)
	}
}

func TestSuspendedTenantRejectsNewAPIKeyAuthentication(t *testing.T) {
	st := openAPIKeyStore(t)
	tenant, err := st.CreateTenant("suspended-tenant", "Suspended tenant", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	full, err := st.CreateAPIKeyForTenant("tenant-key", 0, tenant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.ResolveAPIKey(full); !ok {
		t.Fatal("active tenant key was rejected")
	}
	if err := st.UpdateTenantStatus(tenant.ID, TenantStatusSuspended, 0); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.ResolveAPIKey(full); ok {
		t.Fatal("suspended tenant key remained usable")
	}
	if err := st.UpdateTenantStatus(tenant.ID, TenantStatusActive, 0); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.ResolveAPIKey(full); !ok {
		t.Fatal("tenant key did not resume after activation")
	}
}

func TestAPIKeySuspensionAndRevocationSerialize(t *testing.T) {
	st := openAPIKeyStore(t)
	full, err := st.CreateAPIKey("concurrent-suspension", 0)
	if err != nil {
		t.Fatal(err)
	}
	prefix := auth.PrefixOf(full)
	suspend := make(chan error, 1)
	go func() { suspend <- st.SetAPIKeySuspension(prefix, true) }()
	revokeErr := st.RevokeAPIKey(prefix)
	suspendErr := <-suspend
	if revokeErr != nil || (suspendErr != nil && !errors.Is(suspendErr, ErrAPIKeySuspensionState)) {
		t.Fatalf("concurrent suspension: revoke=%v suspend=%v", revokeErr, suspendErr)
	}
	if st.VerifyAPIKey(full) {
		t.Fatal("a concurrent suspension or revoke left the key usable")
	}
}
