package store

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestAPIKeyAdmissionMigration(t *testing.T) {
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
	m := migrationByVersion(t, 257)
	injected := errors.New("failure after admission migration")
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
		count != 0 || db.Migrator().HasColumn(&APIKey{}, "MaxConcurrent") {
		t.Fatalf("failed migration left schema or marker: count=%d err=%v", count, err)
	}
	for range 2 {
		if err := migrateDB(db, []migration{m}); err != nil {
			t.Fatal(err)
		}
	}
	var marker SchemaMigration
	if err := db.First(&marker, m.Version).Error; err != nil || marker.Name != "api_key_admission_limits" {
		t.Fatalf("marker: %+v, %v", marker, err)
	}
	if !db.Migrator().HasColumn(&APIKey{}, "MaxConcurrent") || !db.Migrator().HasColumn(&APIKey{}, "MaxRPM") {
		t.Fatal("admission columns were not created")
	}
	var row APIKey
	if err := db.First(&row, 1).Error; err != nil || row.MaxConcurrent != 0 || row.MaxRPM != 0 || row.Name != "existing" {
		t.Fatalf("existing row: %+v, %v", row, err)
	}
}
