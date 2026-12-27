package store

import "gorm.io/gorm"

func migrateClusterResourceGrants(db *gorm.DB) error {
	// Kubernetes and Slurm grants use the same explicit grant table. Replaying
	// this schema step must never recreate grants that an operator revoked.
	return db.AutoMigrate(&TenantResourceGrant{})
}
