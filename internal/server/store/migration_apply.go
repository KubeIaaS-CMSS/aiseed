package store

import "gorm.io/gorm"

// migrateDB applies a migration list. The first initialization is atomic
// across the whole list, so an interrupted fresh install remains empty and
// can retry without being mistaken for an old single-tenant installation.
// Established tenant databases retain per-step transactions and markers.
func migrateDB(db *gorm.DB, migrationList []migration) error {
	empty, err := databaseIsEmpty(db)
	if err != nil {
		return err
	}
	if empty {
		return db.Transaction(func(tx *gorm.DB) error {
			return applyMigrationSteps(tx, migrationList)
		})
	}
	return applyMigrationSteps(db, migrationList)
}
