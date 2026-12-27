package store

import (
	"errors"
	"fmt"
	"gorm.io/gorm"
)

// CheckDeleteModel checks removal of registration only; it never contacts a
// node or deletes files. DeleteModel repeats these guards in its transaction.
func (s *Store) CheckDeleteModel(id uint) error { return checkDeleteModel(s.db, id) }

// CheckDeleteModelForTenant performs the same read-only deletion preflight,
// but refuses to resolve a model outside the caller's tenant.  Batch previews
// use this method so a foreign model ID cannot reveal its name or references.
func (s *Store) CheckDeleteModelForTenant(id, tenantID uint) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	return checkDeleteModelForTenant(s.db, id, tenantID)
}

func checkDeleteModel(db *gorm.DB, id uint) error {
	if id == 0 {
		return ErrNotFound
	}
	var model Model
	if err := db.First(&model, id).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	var count int64
	if err := db.Model(&Deployment{}).Where("model_id = ?", id).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("%w: model is used by %d deployment(s)", ErrReferenced, count)
	}
	return checkNoCacheDeletion(db.Where("model_id = ?", id))
}

func checkDeleteModelForTenant(db *gorm.DB, id, tenantID uint) error {
	if id == 0 {
		return ErrNotFound
	}
	var model Model
	if err := db.Where("id = ? AND tenant_id = ?", id, tenantID).First(&model).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	var count int64
	if err := db.Model(&Deployment{}).Where("model_id = ? AND tenant_id = ?", id, tenantID).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("%w: model is used by %d deployment(s)", ErrReferenced, count)
	}
	return checkNoCacheDeletion(db.Where("model_id = ?", id))
}
