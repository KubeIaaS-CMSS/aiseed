package store

import (
	"fmt"
	"time"

	"gorm.io/gorm"
)

func migrateTenantResourceGrants(db *gorm.DB) error {
	if err := db.AutoMigrate(&TenantResourceGrant{}); err != nil {
		return err
	}
	if !db.Migrator().HasTable(&Tenant{}) || !db.Migrator().HasTable(&Storage{}) {
		return fmt.Errorf("tenant resource grant migration requires tenant and storage tables")
	}
	// A fresh installation starts with one built-in local storage. It is a
	// platform fact, but the default tenant still needs an explicit read/use/
	// manage grant to make the initial model path usable. Newly created
	// platform resources are never granted implicitly here.
	tenant, err := ensureDefaultTenant(db)
	if err != nil {
		return err
	}
	var storage Storage
	if err := db.Where("name = ? AND is_default = ?", defaultStorageName, true).First(&storage).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil
		}
		return err
	}
	var existing TenantResourceGrant
	// Treat a revoked grant as a deliberate decision too. Re-running schema
	// initialization must never resurrect a permission that an administrator
	// explicitly removed.
	err = db.Where("tenant_id = ? AND resource_type = ? AND resource_id = ?", tenant.ID, ResourceTypeStorage, storage.ID).First(&existing).Error
	if err == nil {
		return nil
	}
	if err != gorm.ErrRecordNotFound {
		return err
	}
	return db.Create(&TenantResourceGrant{
		TenantID: tenant.ID, ResourceType: ResourceTypeStorage, ResourceID: storage.ID,
		Actions: ResourceGrantActions{Read: true, Use: true, Manage: true},
		Status:  GrantStatusActive, ValidFrom: time.Time{}, Version: 1,
	}).Error
}
