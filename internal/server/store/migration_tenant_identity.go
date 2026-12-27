package store

import "gorm.io/gorm"

// migrateTenantIdentity initializes the identity root for a new installation.
// Only account creation assigns memberships; schema steps do not adopt users.
func migrateTenantIdentity(db *gorm.DB) error {
	if err := db.AutoMigrate(&Tenant{}, &TenantMembership{}, &ManagementSession{}); err != nil {
		return err
	}
	_, err := ensureDefaultTenant(db)
	return err
}
