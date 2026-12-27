package store

import (
	"errors"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

type legacyAuditEvent struct {
	ID            uint `gorm:"primaryKey"`
	TenantID      uint
	ActorUserID   uint
	PrincipalKind string
	Action        string
	ResourceType  string
	ResourceID    string
	ResultCode    string
	CorrelationID string
	Reason        string
	Details       string
	CreatedAt     time.Time
}

func (legacyAuditEvent) TableName() string { return "audit_events" }

func TestAuditIntegrityMigrationBackfillsAndIsIdempotent(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:audit-integrity-migration?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&SchemaMigration{}, &legacyAuditEvent{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&legacyAuditEvent{ID: 7, TenantID: 1, Action: "old", ResultCode: "OK", CreatedAt: time.Unix(100, 0).UTC()}).Error; err != nil {
		t.Fatal(err)
	}
	m := migrationByName(t, "audit_integrity_and_cross_tenant")
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	var row AuditEvent
	if err := db.First(&row, 7).Error; err != nil {
		t.Fatal(err)
	}
	if row.IntegrityHash == "" || row.PreviousHash != "" {
		t.Fatalf("backfilled row = %+v", row)
	}
	firstHash := row.IntegrityHash
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if err := db.First(&row, 7).Error; err != nil || row.IntegrityHash != firstHash {
		t.Fatalf("rerun changed hash: %+v err=%v", row, err)
	}
}

func TestAuditIntegrityMigrationRollsBackSchemaAndMarker(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:audit-integrity-rollback?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&SchemaMigration{}, &legacyAuditEvent{}); err != nil {
		t.Fatal(err)
	}
	m := migrationByName(t, "audit_integrity_and_cross_tenant")
	want := errors.New("inject audit migration failure")
	err = applyMigration(db, migration{Version: m.Version, Name: m.Name, Apply: func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return want
	}})
	if !errors.Is(err, want) {
		t.Fatalf("error = %v", err)
	}
	if db.Migrator().HasColumn(&legacyAuditEvent{}, "integrity_hash") {
		t.Fatal("integrity column survived rollback")
	}
	var count int64
	if err := db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("marker count = %d err=%v", count, err)
	}
}
