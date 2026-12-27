package store

import (
	"errors"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	cloudstore "aiseed.ai/aiseed/internal/server/store/zstack/cloud"
)

func TestCloudLeaseOwnerMigrationAtomicAndIdempotent(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE cloud_resource_leases (id integer primary key, tenant_id integer)").Error; err != nil {
		t.Fatal(err)
	}
	m := migrationByName(t, "cloud_lease_deployment_owner")
	injected := errors.New("injected marker failure")
	err = applyMigration(db, migration{Version: m.Version, Name: m.Name, Apply: func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return injected
	}})
	if !errors.Is(err, injected) {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		var count int64
		if err := db.Model(&SchemaMigration{}).Where("version = ? AND name = ?", m.Version, m.Name).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if (count == 1) != want || db.Migrator().HasColumn(&cloudstore.CloudResourceLease{}, "deployment_id") != want || db.Migrator().HasIndex(&cloudstore.CloudResourceLease{}, "idx_cloud_resource_leases_deployment_id") != want {
			t.Fatalf("owner schema and marker want=%v count=%d", want, count)
		}
	}
	check(false)
	for range 2 {
		if err := migrateDB(db, []migration{m}); err != nil {
			t.Fatal(err)
		}
		check(true)
	}
}
