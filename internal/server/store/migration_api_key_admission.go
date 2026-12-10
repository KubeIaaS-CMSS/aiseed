package store

import "gorm.io/gorm"

func addAPIKeyAdmissionLimits(db *gorm.DB) error {
	if !db.Migrator().HasTable(&APIKey{}) {
		return nil
	}
	for _, column := range []string{"MaxConcurrent", "MaxRPM"} {
		if !db.Migrator().HasColumn(&APIKey{}, column) {
			if err := db.Migrator().AddColumn(&APIKey{}, column); err != nil {
				return err
			}
		}
	}
	return nil
}
