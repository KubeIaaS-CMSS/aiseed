package store

import "gorm.io/gorm"

// migratePlatformTokenTenantScope initializes platform token ownership. Missing tenant
// ownership is an error; initialization never assigns existing rows to a tenant.
func migratePlatformTokenTenantScope(db *gorm.DB) error {
	if err := db.AutoMigrate(&PlatformToken{}); err != nil {
		return err
	}
	return requireTenantOwnedRows(db, &PlatformToken{})
}
