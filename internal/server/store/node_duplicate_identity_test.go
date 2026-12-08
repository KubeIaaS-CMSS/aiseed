package store

import (
	"errors"
	"testing"
	"time"
)

// A database whose nodes predate the identity conflict gains its columns, and
// the record names the other host without touching the node's own identity.
func TestNodeDuplicateIdentityColumnAndRecord(t *testing.T) {
	s := newTestStore(t)
	if err := s.db.Create(&Node{UUID: "legacy", Name: "ai-ebm-6", Hostname: "ai-ebm-6"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := dropColumns(s.db, "nodes", "duplicate_host", "duplicate_seen_at"); err != nil {
		t.Fatal(err)
	}
	m := migrationByName(t, "node_duplicate_identity")
	if err := s.db.Exec("DELETE FROM schema_migrations WHERE version = ?", m.Version).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(s.db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	if !s.db.Migrator().HasColumn(&Node{}, "DuplicateHost") || !s.db.Migrator().HasColumn(&Node{}, "DuplicateSeenAt") {
		t.Fatal("nodes has no identity conflict columns")
	}

	at := time.Date(2026, 12, 7, 11, 47, 0, 0, time.UTC)
	if err := s.SetNodeDuplicateIdentity("legacy", " ai-ebm-2 ", at); err != nil {
		t.Fatal(err)
	}
	node, err := s.NodeByUUID("legacy")
	if err != nil {
		t.Fatal(err)
	}
	if node.DuplicateHost != "ai-ebm-2" || node.DuplicateSeenAt == nil || !node.DuplicateSeenAt.Equal(at) {
		t.Fatalf("recorded = %q / %v", node.DuplicateHost, node.DuplicateSeenAt)
	}
	if node.Name != "ai-ebm-6" || node.Hostname != "ai-ebm-6" {
		t.Fatalf("the record changed the node's identity: %q / %q", node.Name, node.Hostname)
	}

	if err := s.SetNodeDuplicateIdentity("absent", "ai-ebm-2", at); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown node = %v", err)
	}
}
