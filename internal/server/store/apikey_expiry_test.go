package store

import (
	"crypto/sha256"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/auth"
)

func TestAPIKeyExpiryMigration(t *testing.T) {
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
	m := migrationByVersion(t, 254)
	injected := errors.New("failure after column addition")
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
		count != 0 || db.Migrator().HasColumn(&APIKey{}, "ExpiresAt") {
		t.Fatalf("failed migration left schema or marker: count=%d err=%v", count, err)
	}
	for range 2 {
		if err := migrateDB(db, []migration{m}); err != nil {
			t.Fatal(err)
		}
	}
	var marker SchemaMigration
	if err := db.First(&marker, m.Version).Error; err != nil || marker.Name != "api_key_expiry" {
		t.Fatalf("marker: %+v, %v", marker, err)
	}
	var row APIKey
	if err := db.First(&row, 1).Error; err != nil || row.ExpiresAt != nil || row.Name != "existing" {
		t.Fatalf("existing row: %+v, %v", row, err)
	}
}

func TestAPIKeyIssuanceWindow(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	minimum, maximum := TokenExpiryBounds(now)
	for _, tc := range []struct {
		deadline time.Time
		ok       bool
	}{
		{minimum.Add(-time.Nanosecond), false},
		{minimum, false},
		{minimum.Add(time.Nanosecond), true},
		{maximum, true},
		{maximum.Add(time.Nanosecond), false},
	} {
		if validAPIKeyExpiry(&tc.deadline, now) != tc.ok {
			t.Errorf("expiry %v: want valid=%t", tc.deadline, tc.ok)
		}
	}
}

func TestAPIKeyExpiryHotCacheAndInternalScope(t *testing.T) {
	calls := countSlowChecks(t)
	st := openAPIKeyStore(t)
	start := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	now := start
	st.apiKeys.now = func() time.Time { return now }
	dep := scopeTestDeployment(t, st, "expiry-grant")
	deadline := start.Add(24 * time.Hour)
	createCredentialOwner(t, st, 7)
	full, err := st.CreateScopedAPIKeyWithExpiry("limited", 7, APIKeyScope{Restricted: true, DeploymentIDs: []uint{dep}}, &deadline)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := st.UserAPIKeys(7)
	if err != nil || len(keys) != 1 || keys[0].ExpiresAt == nil || !keys[0].ExpiresAt.Equal(deadline) || !keys[0].CreatedAt.Equal(start) {
		t.Fatalf("persisted expiry: %+v, %v", keys, err)
	}
	now = deadline.Add(-time.Nanosecond)
	identity, ok := st.ResolveAPIKey(full)
	if !ok || !identity.Allows(dep) || identity.Allows(dep+1) {
		t.Fatal("unexpired key should authenticate only for the granted deployment")
	}
	used := lastUsed(t, st, auth.PrefixOf(full))
	if used == nil {
		t.Fatal("accepted call did not record last_used")
	}
	for _, at := range []time.Time{deadline, deadline.Add(2 * time.Minute)} {
		now = at
		if identity, ok := st.ResolveAPIKey(full); ok || identity.KeyID != 0 {
			t.Fatalf("accepted expired key at %v: %+v", now, identity)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("crossing expiry rehashed the cached key: %d checks", calls.Load())
	}
	if after := lastUsed(t, st, auth.PrefixOf(full)); after == nil || !after.Equal(*used) {
		t.Fatalf("rejected calls changed last_used: before %v, after %v", used, after)
	}
	scope, err := st.APIKeyScopeByID(identity.KeyID)
	if err != nil || !scope.Allows(dep) || scope.Allows(dep+1) {
		t.Fatalf("expiry affected accepted work's scope: %+v, %v", scope, err)
	}
	now = deadline.Add(apiKeyCacheTTL)
	if st.VerifyAPIKey(full) || calls.Load() != 1 {
		t.Fatal("cold lookup after expiry accepted or rehashed the key")
	}
}

func TestAPIKeyExpiryDuringHash(t *testing.T) {
	st := openAPIKeyStore(t)
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	st.apiKeys.now = func() time.Time { return now }
	deadline := now.Add(24 * time.Hour)
	full, err := st.CreateScopedAPIKeyWithExpiry("slow", 0, APIKeyScope{}, &deadline)
	if err != nil {
		t.Fatal(err)
	}
	original := verifyAPIKeyHash
	t.Cleanup(func() { verifyAPIKeyHash = original })
	checked := false
	verifyAPIKeyHash = func(key, hash string) bool {
		checked = true
		now = now.Add(24 * time.Hour)
		return original(key, hash)
	}
	if st.VerifyAPIKey(full) || !checked {
		t.Fatal("a hash that crossed the deadline must not authenticate")
	}
	if lastUsed(t, st, auth.PrefixOf(full)) != nil {
		t.Fatal("a rejected hash updated last_used")
	}
}

func TestAPIKeyExpiryWaiterRechecksPublishedSuccess(t *testing.T) {
	st := openAPIKeyStore(t)
	full, err := st.CreateAPIKey("inflight", 0)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := st.ListAPIKeys()
	if err != nil || len(keys) != 1 {
		t.Fatalf("list keys: %+v, %v", keys, err)
	}
	deadline := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	st.apiKeys.now = func() time.Time { return deadline }
	// Simulate a leader that decided success just before the deadline.
	// Keep its published result joinable to make this interleaving deterministic.
	digest := sha256.Sum256([]byte(full))
	call, _ := st.apiKeys.join(digest)
	call.identity = APIKeyIdentity{KeyID: keys[0].ID}
	call.deadline, call.ok = &deadline, true
	close(call.done)
	if st.VerifyAPIKey(full) {
		t.Fatal("a waiter reused a success made before the deadline")
	}
	if lastUsed(t, st, auth.PrefixOf(full)) != nil {
		t.Fatal("a rejected waiter updated last_used")
	}
}
