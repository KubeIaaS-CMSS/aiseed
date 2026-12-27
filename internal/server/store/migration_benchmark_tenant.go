package store

import "gorm.io/gorm"

// migrateBenchmarkTenantScope initializes benchmark ownership. Missing tenant
// ownership is an error; initialization never assigns existing rows to a tenant.
func migrateBenchmarkTenantScope(db *gorm.DB) error {
	if err := db.AutoMigrate(&BenchmarkRun{}); err != nil {
		return err
	}
	return requireTenantOwnedRows(db, &BenchmarkRun{})
}
