package imagecatalog

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

// Old single-tenant databases are outside the multi-tenant installation
// boundary (ADR 0103). Startup must reject the historical benchmark lineage
// before migrations or catalog seeding mutate the file.
func TestSyncSeedRejectsBenchmarkLineageWithoutTenantMigration(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "store", "testdata", "benchmark_lineage_v40.sql"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "aiseed.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if line = strings.TrimSpace(line); line == "" || strings.HasPrefix(line, "--") {
			continue
		}
		if err := db.Exec(line).Error; err != nil {
			t.Fatalf("fixture statement %q: %v", line, err)
		}
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(path, bus.New())
	if st != nil {
		_ = st.Close()
	}
	if !errors.Is(err, store.ErrSchemaIncompatible) {
		t.Fatalf("historical benchmark lineage admitted: store=%v err=%v", st != nil, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("rejected historical database changed: %v", err)
	}
}
