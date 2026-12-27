package store

import "gorm.io/gorm"

// migrateDeploymentTenantScope initializes deployment ownership. Missing tenant
// ownership is an error; initialization never assigns existing rows to a tenant.
func migrateDeploymentTenantScope(db *gorm.DB) error {
	if err := db.AutoMigrate(&Deployment{}); err != nil {
		return err
	}
	return requireTenantOwnedRows(db, &Deployment{})
}
