package store

import "gorm.io/gorm"

// migrateProviderTenantScope initializes provider credential ownership. Missing tenant
// ownership is an error; initialization never assigns existing rows to a tenant.
func migrateProviderTenantScope(db *gorm.DB) error {
	if err := db.AutoMigrate(&Provider{}); err != nil {
		return err
	}
	return requireTenantOwnedRows(db, &Provider{})
}
