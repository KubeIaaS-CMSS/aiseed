package store

import (
	"errors"
	"strings"
	"testing"

	"gorm.io/gorm"
)

func TestBatchTenantPageIndexMigration(t *testing.T) {
	db := newTestStore(t).DB()
	m := migrationByName(t, "batch_tenant_page_indexes")
	if err := db.Where("version = ?", m.Version).Delete(&SchemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"batches", "batch_files"} {
		name := "idx_" + table + "_tenant_created"
		if err := db.Exec("DROP INDEX " + name).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("CREATE INDEX " + name + " ON " + table + "(tenant_id)").Error; err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string, marker int64) {
		t.Helper()
		var count int64
		if err := db.Model(&SchemaMigration{}).Where("version = ? AND name = ?", m.Version, m.Name).Count(&count).Error; err != nil || count != marker {
			t.Fatalf("marker %d %v", count, err)
		}
		for _, name := range []string{"idx_batches_tenant_created", "idx_batch_files_tenant_created"} {
			var cols []string
			if err := db.Raw("SELECT name FROM pragma_index_info(?) ORDER BY seqno", name).Scan(&cols).Error; err != nil || strings.Join(cols, ",") != want {
				t.Fatalf("%s: %v %v", name, cols, err)
			}
		}
	}
	injected := errors.New("after index replacement")
	failed := m
	failed.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return injected
	}
	if err := applyMigration(db, failed); !errors.Is(err, injected) {
		t.Fatal(err)
	}
	check("tenant_id", 0)
	for range 2 {
		if err := migrateDB(db, []migration{m}); err != nil {
			t.Fatal(err)
		}
		check("tenant_id,created_at,id", 1)
	}
}
