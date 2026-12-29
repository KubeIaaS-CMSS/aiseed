package store

import (
	"errors"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestInstanceGrantDrainMigration(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:grant-drain-migration?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	for _, stmt := range []string{
		"CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT, applied_at DATETIME)",
		"CREATE TABLE instances (id INTEGER PRIMARY KEY, uuid TEXT)",
		"INSERT INTO instances (id, uuid) VALUES (1, 'existing')",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	m := migrationByVersion(t, 287)
	injected := errors.New("injected failure after schema update")
	failing := m
	failing.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return injected
	}
	if err := applyMigration(db, failing); !errors.Is(err, injected) {
		t.Fatalf("migration rollback error = %v", err)
	}
	var marker SchemaMigration
	if err := db.First(&marker, m.Version).Error; !errors.Is(err, gorm.ErrRecordNotFound) || db.Migrator().HasColumn(&Instance{}, "GrantDrainStartedAt") {
		t.Fatalf("failed migration left schema or marker: %v", err)
	}
	for range 2 {
		if err := migrateDB(db, []migration{m}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.First(&marker, m.Version).Error; err != nil || marker.Name != m.Name {
		t.Fatalf("marker = %+v, err=%v", marker, err)
	}
	var in Instance
	if err := db.Select("uuid", "grant_drain_started_at").First(&in, 1).Error; err != nil || in.UUID != "existing" || in.GrantDrainStartedAt != nil {
		t.Fatalf("existing instance = %+v, err=%v", in, err)
	}
}
