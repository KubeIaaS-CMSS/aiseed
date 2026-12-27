package store

import "gorm.io/gorm"

func migrateTenantQuota(db *gorm.DB) error {
	return db.AutoMigrate(&TenantQuotaPolicy{}, &TenantQuotaUsage{}, &TenantQuotaReservation{})
}
