package store

import "gorm.io/gorm"

func migrateAuditEvents(db *gorm.DB) error {
	return db.AutoMigrate(&AuditEvent{})
}

// migrateAuditIntegrity adds the explicit actor/target tenant fields and
// backfills the append-only hash chain for events created before the fields
// existed. Existing rows are ordered by their immutable primary key.
func migrateAuditIntegrity(db *gorm.DB) error {
	if err := db.AutoMigrate(&AuditEvent{}); err != nil {
		return err
	}
	var rows []AuditEvent
	if err := db.Order("id asc").Find(&rows).Error; err != nil {
		return err
	}
	previous := ""
	for i := range rows {
		rows[i].PreviousHash = previous
		hash, err := auditHash(&rows[i])
		if err != nil {
			return err
		}
		if err := db.Model(&AuditEvent{}).Where("id = ?", rows[i].ID).Updates(map[string]any{"previous_hash": previous, "integrity_hash": hash}).Error; err != nil {
			return err
		}
		previous = hash
	}
	return nil
}
