package store

import (
	"errors"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestTenantLocalAccountMigrationRetainsPlatformUsernameAndChangesUniqueness(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(t.TempDir()+"/accounts.db"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	for _, stmt := range []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT, password_hash TEXT, role TEXT, local_admin NUMERIC, created_at DATETIME, updated_at DATETIME)`,
		`CREATE UNIQUE INDEX idx_users_username ON users(username)`,
		`INSERT INTO users(id, username, password_hash, role, local_admin) VALUES (1, 'analyst', 'unchanged-hash', 'admin', 1)`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	m := migrationByName(t, "tenant_local_accounts")
	injected := errors.New("injected before marker commit")
	failed := m
	failed.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return injected
	}
	if err := migrateDB(db, []migration{failed}); !errors.Is(err, injected) {
		t.Fatalf("migration failure=%v", err)
	}
	if db.Migrator().HasColumn(&User{}, "LoginTenantID") || !db.Migrator().HasIndex(&User{}, "idx_users_username") {
		t.Fatal("migration failure left a partial identity schema")
	}
	var markers int64
	if err := db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers).Error; err != nil || markers != 0 {
		t.Fatalf("marker survived rollback: %d %v", markers, err)
	}
	for range 2 {
		if err := migrateDB(db, []migration{m}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Model(&SchemaMigration{}).Where("version = ? AND name = ?", m.Version, m.Name).Count(&markers).Error; err != nil || markers != 1 {
		t.Fatalf("expected one committed marker: %d %v", markers, err)
	}
	var platform User
	if err := db.First(&platform, 1).Error; err != nil || platform.LoginTenantID != 0 || platform.PasswordHash != "unchanged-hash" || !platform.LocalAdmin {
		t.Fatalf("platform identity changed: %v", err)
	}
	// Version 283 predates login_status. Exercise this migration's columns
	// without asking GORM to insert fields introduced by later migrations.
	const insertAccount = `INSERT INTO users (username, login_tenant_id, role) VALUES (?, ?, ?)`
	for _, ns := range []uint{2, 3} {
		if err := db.Exec(insertAccount, "analyst", ns, "user").Error; err != nil {
			t.Fatalf("distinct namespace could not reuse username: %v", err)
		}
	}
	if err := db.Exec(insertAccount, "analyst", 2, "user").Error; err == nil {
		t.Fatal("duplicate username within one namespace was accepted")
	}
}
