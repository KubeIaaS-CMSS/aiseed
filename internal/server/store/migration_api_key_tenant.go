package store

import "gorm.io/gorm"

// migrateAPIKeyTenantScope initializes gateway key ownership. Missing tenant
// ownership is an error; initialization never assigns existing rows to a tenant.
func migrateAPIKeyTenantScope(db *gorm.DB) error {
	if err := db.AutoMigrate(&APIKey{}); err != nil {
		return err
	}
	return requireTenantOwnedRows(db, &APIKey{})
}
