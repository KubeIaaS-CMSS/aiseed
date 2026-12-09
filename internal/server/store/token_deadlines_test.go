package store

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestUpcomingTokenDeadlinesVisibilityAndWindow(t *testing.T) {
	s := openAPIKeyStore(t)
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	end := now.Add(5 * 24 * time.Hour)
	later := end.Add(time.Second)
	near := now.Add(time.Hour)
	keys := []APIKey{
		{Name: "own", Prefix: "gw-own", UserID: 1, ExpiresAt: &near},
		{Name: "other", Prefix: "gw-other", UserID: 2, ExpiresAt: &end},
		{Name: "legacy", Prefix: "gw-legacy", ExpiresAt: &end},
		{Name: "expired", Prefix: "gw-expired", UserID: 1, ExpiresAt: &now},
		{Name: "revoked", Prefix: "gw-revoked", UserID: 1, ExpiresAt: &near, RevokedAt: &now},
		{Name: "permanent", Prefix: "gw-permanent", UserID: 1},
		{Name: "later", Prefix: "gw-later", UserID: 1, ExpiresAt: &later},
	}
	if err := s.db.Create(&keys).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Create(&[]PlatformToken{
		{Name: "own-platform", Hash: "own", UserID: 1, ExpiresAt: &near},
		{Name: "other-platform", Hash: "other", UserID: 2, ExpiresAt: &near},
	}).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		admin bool
		names []string
	}{
		{false, []string{"own", "own-platform"}},
		{true, []string{"own", "own-platform", "other", "legacy"}},
	} {
		rows, err := s.UpcomingTokenDeadlines(1, tc.admin, now, end)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, row := range rows {
			names = append(names, row.Name)
		}
		if !reflect.DeepEqual(names, tc.names) {
			t.Fatalf("admin=%t: visible rows = %v, want %v", tc.admin, names, tc.names)
		}
	}
}

func TestTokenExpiryIndexesMigrationWithMissingTables(t *testing.T) {
	for _, table := range []string{"none", "api_keys", "platform_tokens"} {
		t.Run(table, func(t *testing.T) {
			db := openUpgradeCompatibilityDB(t)
			if table != "none" {
				if err := db.Exec("CREATE TABLE " + table + " (id INTEGER PRIMARY KEY, expires_at DATETIME)").Error; err != nil {
					t.Fatal(err)
				}
			}
			m := migrationByName(t, "token_expiry_indexes")
			for range 2 {
				if err := migrateDB(db, []migration{m}); err != nil {
					t.Fatal(err)
				}
			}
			for _, schema := range []struct {
				table string
				model any
			}{{"api_keys", &APIKey{}}, {"platform_tokens", &PlatformToken{}}} {
				present := schema.table == table
				if db.Migrator().HasTable(schema.model) != present || db.Migrator().HasIndex(schema.model, "ExpiresAt") != present {
					t.Fatalf("%s: must index existing tables without creating missing ones", schema.table)
				}
			}
			var marker SchemaMigration
			if err := db.First(&marker, m.Version).Error; err != nil || marker.Name != m.Name {
				t.Fatalf("migration marker: %+v, %v", marker, err)
			}
		})
	}
}

func TestTokenExpiryIndexesMigration(t *testing.T) {
	s := openAPIKeyStore(t)
	m := migrationByName(t, "token_expiry_indexes")
	for _, model := range []any{&APIKey{}, &PlatformToken{}} {
		if !s.db.Migrator().HasIndex(model, "ExpiresAt") {
			t.Fatalf("missing expiry index for %T", model)
		}
		if err := s.db.Migrator().DropIndex(model, "ExpiresAt"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.db.Delete(&SchemaMigration{}, m.Version).Error; err != nil {
		t.Fatal(err)
	}
	failure := errors.New("after expiry index creation")
	broken := m
	broken.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return failure
	}
	if err := applyMigration(s.db, broken); !errors.Is(err, failure) {
		t.Fatalf("migration error = %v", err)
	}
	var marker SchemaMigration
	if err := s.db.First(&marker, m.Version).Error; !errors.Is(err, gorm.ErrRecordNotFound) ||
		s.db.Migrator().HasIndex(&APIKey{}, "ExpiresAt") || s.db.Migrator().HasIndex(&PlatformToken{}, "ExpiresAt") {
		t.Fatal("failed migration left an index or its marker")
	}
	for range 2 {
		if err := migrateDB(s.db, []migration{m}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.db.First(&marker, m.Version).Error; err != nil || marker.Name != m.Name ||
		!s.db.Migrator().HasIndex(&APIKey{}, "ExpiresAt") || !s.db.Migrator().HasIndex(&PlatformToken{}, "ExpiresAt") {
		t.Fatalf("migration did not record its indexes and marker: %+v %v", marker, err)
	}
}
