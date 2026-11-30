package store

import (
	"errors"
	"testing"

	"gorm.io/gorm"
)

// A fresh database replays the retired outbox migrations and then drops the
// table; an upgraded database drops it when the marker is removed. The drop
// is idempotent and its schema change and marker roll back together.
func TestDropCommittedNotificationsMigration(t *testing.T) {
	s := newTestStore(t)
	if s.db.Migrator().HasTable("committed_notifications") {
		t.Fatal("new store still has the outbox table")
	}

	create := migrationByName(t, "committed_notifications")
	drop := migrationByName(t, "drop_committed_notifications")
	// The fresh store already recorded 240, so replay it to recreate the table.
	if err := s.db.Exec("DELETE FROM schema_migrations WHERE version = ?", create.Version).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(s.db, []migration{create, drop}); err != nil {
		t.Fatal(err)
	}
	if !s.db.Migrator().HasTable("committed_notifications") {
		t.Fatal("replaying the retired migration did not create the table")
	}
	if err := s.db.Exec("DELETE FROM schema_migrations WHERE version = ?", drop.Version).Error; err != nil {
		t.Fatal(err)
	}

	boom := errors.New("after drop")
	failed := drop
	failed.Apply = func(tx *gorm.DB) error {
		if err := drop.Apply(tx); err != nil {
			return err
		}
		return boom
	}
	if err := applyMigration(s.db, failed); !errors.Is(err, boom) {
		t.Fatalf("rollback = %v", err)
	}
	if !s.db.Migrator().HasTable("committed_notifications") {
		t.Fatal("the failed transaction dropped the table")
	}
	var count int64
	if err := s.db.Model(&SchemaMigration{}).Where("version = ?", drop.Version).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("the failed transaction kept the marker: %d %v", count, err)
	}

	for range 2 {
		if err := migrateDB(s.db, []migration{drop}); err != nil {
			t.Fatal(err)
		}
	}
	if s.db.Migrator().HasTable("committed_notifications") {
		t.Fatal("committed_notifications still present after the drop")
	}
	var marker SchemaMigration
	if err := s.db.First(&marker, drop.Version).Error; err != nil || marker.Name != "drop_committed_notifications" {
		t.Fatalf("marker = %+v %v", marker, err)
	}
}
