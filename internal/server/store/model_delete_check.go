package store

import (
	"errors"
	"fmt"
	"gorm.io/gorm"
)

// CheckDeleteModel checks removal of registration only; it never contacts a
// node or deletes files. DeleteModel repeats these guards in its transaction.
func (s *Store) CheckDeleteModel(id uint) error { return checkDeleteModel(s.db, id) }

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
