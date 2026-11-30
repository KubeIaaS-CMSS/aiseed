package store

import "gorm.io/gorm"

// dropCommittedNotifications removes the outbox table. Its only writer was
// the authenticated settings path, which had no production reader: the bus
// hint after commit is process-local delivery, and the scanner that replayed
// owed notifications was never wired into startup. Keeping the table would
// retain unpublished rows with nobody to publish them.
func dropCommittedNotifications(db *gorm.DB) error {
	if !db.Migrator().HasTable("committed_notifications") {
		return nil
	}
	return db.Migrator().DropTable("committed_notifications")
}
