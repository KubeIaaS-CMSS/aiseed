package store

import (
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func migrateTenantQuota(db *gorm.DB) error {
	if err := db.AutoMigrate(&TenantQuotaPolicy{}, &TenantQuotaUsage{}, &TenantQuotaReservation{}); err != nil {
		return err
	}
	var ids []uint
	if err := db.Model(&Tenant{}).Order("id").Pluck("id", &ids).Error; err != nil {
		return err
	}
	for _, id := range ids {
		if err := initializeTenantQuotaPoliciesTx(db, id); err != nil {
			return err
		}
	}
	return nil
}

func initializeTenantQuotaPoliciesTx(db *gorm.DB, tenantID uint) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	for _, dimension := range tenantQuotaDimensions() {
		row := TenantQuotaPolicy{TenantID: tenantID, Dimension: dimension, Limit: 0}
		if err := db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "tenant_id"}, {Name: "dimension"}}, DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}
	}
	return nil
}
