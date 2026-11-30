package store

import "testing"

// The raw topology output had no reader; the parsed model beside it is what the
// API and placement use, so it has to survive the drop, along with the indexes
// the table already had.
func TestNodeTopologyRawIsDropped(t *testing.T) {
	db := historicalSchemaDB(t,
		`CREATE TABLE nodes (id INTEGER PRIMARY KEY, uuid TEXT, topo_raw TEXT, topo_json TEXT)`,
		`CREATE INDEX idx_nodes_uuid ON nodes(uuid)`,
		`INSERT INTO nodes(id, uuid, topo_raw, topo_json) VALUES(1, 'n-1', 'GPU0 GPU1', '{"cards":[]}')`,
	)
	if err := migrateDB(db, []migration{migrationByVersion(t, 252)}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if db.Migrator().HasColumn("nodes", "topo_raw") {
		t.Fatal("topo_raw survived the drop")
	}
	var topo string
	if err := db.Raw("SELECT topo_json FROM nodes WHERE id = 1").Scan(&topo).Error; err != nil {
		t.Fatalf("read topo_json: %v", err)
	}
	if topo != `{"cards":[]}` {
		t.Fatalf("topo_json = %q, want the parsed model", topo)
	}
	if !db.Migrator().HasIndex("nodes", "idx_nodes_uuid") {
		t.Fatal("the drop lost an index")
	}
	// Running it again is a no-op rather than an error: a migration replayed
	// against a database that already matches must not stop the server.
	if err := dropNodeTopologyRaw(db); err != nil {
		t.Fatalf("rerun: %v", err)
	}
}
