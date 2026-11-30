package store

import "gorm.io/gorm"

// dropNodeTopologyRaw drops the node's copy of the topology tool's output.
// topo_json holds the parsed model the API and placement read; the raw text had
// no reader at all and was a few kilobytes on every row of every node read
// (ListNodes, the fleet snapshot, each NodeByUUID).
//
// Nothing is lost that a later report cannot recreate: an agent still sends
// TopoRaw, and the parse step still runs on it before the row is written.
func dropNodeTopologyRaw(db *gorm.DB) error {
	if !db.Migrator().HasTable("nodes") {
		return nil
	}
	present, err := tableHasColumn(db, "nodes", "topo_raw")
	if err != nil || !present {
		return err
	}
	return dropColumns(db, "nodes", "topo_raw")
}
