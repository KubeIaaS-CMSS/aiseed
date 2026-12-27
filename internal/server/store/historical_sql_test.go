package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/bus"
)

// Partial fixtures that skip initial schema creation still need the account
// table created by that step. Leave the tenant login columns to 283 and 284.
func seedHistoricalUsersTable(t *testing.T, db *gorm.DB) {
	t.Helper()
	if db.Migrator().HasTable(&User{}) {
		return
	}
	for _, sql := range []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT, password_hash TEXT, role TEXT, local_admin NUMERIC NOT NULL DEFAULT false, created_at DATETIME, updated_at DATETIME)`,
		`CREATE UNIQUE INDEX idx_users_username ON users (username)`,
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
}

// openHistoricalSQLStore tests the complete SQL repair chain with explicitly
// owned fixture data. It is not an upgrade path: production Open rejects the
// original fixtures below. The fixture declares a known tenant before running
// any repair so tenant migrations cannot guess ownership on its behalf.
func openHistoricalSQLStore(t *testing.T, path string) (*Store, error) {
	t.Helper()
	if path == "" {
		path = filepath.Join(t.TempDir(), "historical-sql.db")
	}
	db := openSQLiteFile(t, path)
	seedHistoricalUsersTable(t, db)
	if err := db.AutoMigrate(&Tenant{}); err != nil {
		return nil, err
	}
	tenant := Tenant{ID: 900, Slug: "sql-repair-fixture", Name: "SQL repair fixture", Status: TenantStatusActive}
	if err := db.FirstOrCreate(&tenant, "id = ?", tenant.ID).Error; err != nil {
		return nil, err
	}
	for _, model := range []any{&APIKey{}, &PlatformToken{}, &Deployment{}, &Model{}, &Batch{}, &BenchmarkRun{}, &Provider{}, &TerminalSession{}, &AIConfig{}} {
		if !db.Migrator().HasTable(model) || db.Migrator().HasColumn(model, "TenantID") {
			continue
		}
		if err := db.Migrator().AddColumn(model, "TenantID"); err != nil {
			return nil, err
		}
		if err := db.Model(model).Where("tenant_id IS NULL OR tenant_id = 0").Update("tenant_id", tenant.ID).Error; err != nil {
			return nil, err
		}
	}
	if err := migrateDB(db, migrations); err != nil {
		return nil, err
	}
	return &Store{db: db, Bus: bus.New()}, nil
}

func TestOpenRejectsHistoricalLineagesWithoutChangingFiles(t *testing.T) {
	for _, fixture := range []string{"benchmark_lineage_v40.sql", "image_lineage_v40.sql"} {
		t.Run(fixture, func(t *testing.T) {
			path := historicalLineageDB(t, fixture, legacyLeftoverRows...)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for attempt := 0; attempt < 2; attempt++ {
				st, err := Open(path, bus.New())
				if st != nil {
					_ = st.Close()
				}
				if st != nil || !errors.Is(err, ErrSchemaIncompatible) {
					t.Fatalf("historical installation admitted: store=%v err=%v", st != nil, err)
				}
				after, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(before, after) {
					t.Fatalf("rejected historical file changed: %v", err)
				}
			}
		})
	}
}
