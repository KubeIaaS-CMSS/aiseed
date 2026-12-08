package store

import "gorm.io/gorm"

// addNodeDuplicateIdentity adds the host the hub last saw take a node's session
// from the agent holding it, and when. Two agents presenting one node's
// credential replace each other's connection, so the node's name and hostname
// keep changing; the node list states that cause while the trade is recent
// instead of showing a node that renames itself for no visible reason.
func addNodeDuplicateIdentity(db *gorm.DB) error {
	if !db.Migrator().HasTable(&Node{}) {
		return nil
	}
	for _, col := range []string{"DuplicateHost", "DuplicateSeenAt"} {
		if !db.Migrator().HasColumn(&Node{}, col) {
			if err := db.Migrator().AddColumn(&Node{}, col); err != nil {
				return err
			}
		}
	}
	return nil
}
