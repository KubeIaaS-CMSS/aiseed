package store

import "gorm.io/gorm"

func addAPIKeyExpiry(db *gorm.DB) error {
	if !db.Migrator().HasTable(&APIKey{}) || db.Migrator().HasColumn(&APIKey{}, "ExpiresAt") {
		return nil
	}
	return db.Migrator().AddColumn(&APIKey{}, "ExpiresAt")
}

func addTokenExpiryIndexes(db *gorm.DB) error {
	for _, model := range []any{&APIKey{}, &PlatformToken{}} {
		if !db.Migrator().HasTable(model) {
			continue
		}
		if !db.Migrator().HasIndex(model, "ExpiresAt") {
			if err := db.Migrator().CreateIndex(model, "ExpiresAt"); err != nil {
				return err
			}
		}
	}
	return nil
}
