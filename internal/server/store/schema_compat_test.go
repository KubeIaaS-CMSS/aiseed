package store

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestOpenRefusesNewerDatabaseBeforeApplyingMigrations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "future.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	future := LatestMigration() + 1
	if err := db.Create(&SchemaMigration{Version: future, Name: "future_migration"}).Error; err != nil {
		t.Fatal(err)
	}

	st, err := Open(path, nil)
	if st != nil {
		_ = st.Close()
	}
	if st != nil || !errors.Is(err, ErrSchemaIncompatible) {
		t.Fatalf("Open returned store=%v, error=%v, want schema incompatibility", st != nil, err)
	}
	var markers []SchemaMigration
	if err := db.Find(&markers).Error; err != nil || len(markers) != 1 || markers[0].Version != future || markers[0].Name != "future_migration" {
		t.Fatalf("schema changed: %+v, %v", markers, err)
	}
	if db.Migrator().HasTable(&APIKey{}) {
		t.Fatal("opening the newer database ran an older migration")
	}
}
