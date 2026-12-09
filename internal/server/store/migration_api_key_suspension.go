package store

import "gorm.io/gorm"

func addAPIKeySuspension(db *gorm.DB) error {
	if !db.Migrator().HasTable(&APIKey{}) {
		return nil
	}
	if !db.Migrator().HasColumn(&APIKey{}, "SuspendedAt") {
		if err := db.Migrator().AddColumn(&APIKey{}, "SuspendedAt"); err != nil {
			return err
		}
	}
	if !db.Migrator().HasIndex(&APIKey{}, "SuspendedAt") {
		return db.Migrator().CreateIndex(&APIKey{}, "SuspendedAt")
	}
	return nil
}
