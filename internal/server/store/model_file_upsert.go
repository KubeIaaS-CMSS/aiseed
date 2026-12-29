package store

import (
	"errors"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/proto"
)

// UpsertModelFile records a model's files in a storage. A row without a
// storage belongs to the default local storage.
func (s *Store) UpsertModelFile(mf *ModelFile) (*ModelFile, error) {
	ref := s.resolveRef(FileRef{ModelID: mf.ModelID, StorageID: mf.StorageID, NodeID: mf.NodeID})
	mf.StorageID = ref.StorageID
	release, ok := s.tryPinModelFiles([]FileRef{ref})
	if !ok {
		return nil, ErrStateChanged
	}
	defer release()
	result, reason := mf, "created"
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := checkSharedDirectoryDeletion(tx, ref); err != nil {
			return err
		}
		var existing ModelFile
		err := refQuery(tx, ref).First(&existing).Error
		if err == nil {
			if existing.State == proto.MFDeleting {
				return ErrCacheDeletionPending
			}
			path := mf.Path
			if path == "" { // Struct updates leave zero-valued fields unchanged.
				path = existing.Path
			}
			if err := sharedModelPathConflict(tx, ref, path); err != nil {
				return err
			}
			mf.ID = existing.ID
			res := tx.Model(&existing).Where("state <> ?", proto.MFDeleting).Updates(mf)
			if res.Error != nil {
				return modelFilePathWriteError(tx, ref, path, res.Error)
			}
			if res.RowsAffected == 0 {
				return ErrCacheDeletionPending
			}
			if err := tx.First(&existing, existing.ID).Error; err != nil {
				return err
			}
			if err := syncModelFileQuotaTx(tx, &existing); err != nil {
				return err
			}
			result, reason = &existing, "upsert"
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := sharedModelPathConflict(tx, ref, mf.Path); err != nil {
			return err
		}
		if err := tx.Create(mf).Error; err != nil {
			return modelFilePathWriteError(tx, ref, mf.Path, err)
		}
		if err := syncModelFileQuotaTx(tx, mf); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.publishModelFile(result.ID, reason)
	return result, nil
}
