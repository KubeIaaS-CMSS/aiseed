package store

import "gorm.io/gorm"

func migrateDeploymentGrantDrain(db *gorm.DB) error {
	return db.AutoMigrate(&Deployment{})
}

func migrateInstanceGrantDrain(db *gorm.DB) error {
	if db.Migrator().HasColumn(&Instance{}, "GrantDrainStartedAt") {
		return nil
	}
	return db.Migrator().AddColumn(&Instance{}, "GrantDrainStartedAt")
}
