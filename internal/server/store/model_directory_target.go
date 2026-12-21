package store

import (
	"gorm.io/gorm"
)

func checkDirectoryDeletionTarget(tx *gorm.DB, storageID uint, target DirectoryDeletionTarget) error {
	if target.Storage.ID != storageID || target.Storage.UpdatedAt.IsZero() || target.Root == "" {
		return ErrStateChanged
	}
	var storage Storage
	if err := tx.First(&storage, storageID).Error; err != nil {
		return err
	}
	if !storage.UpdatedAt.Equal(target.Storage.UpdatedAt) {
		return ErrStateChanged
	}
	var node Node
	if err := tx.First(&node, target.NodeID).Error; err != nil {
		return err
	}
	var targets []StorageNode
	if err := tx.Where("storage_id = ? AND node_id IN ?", storageID, []uint{0, target.NodeID}).Order("id asc").Find(&targets).Error; err != nil {
		return err
	}
	labels, err := NodeLabels(node.Labels)
	if err != nil {
		return err
	}
	eff, applies := effectiveStorage(storage, canonicalStorageNodes(targets), node.ID, labels)
	if !applies || eff.Path != target.Root || !storage.Enabled {
		return ErrStateChanged
	}
	return nil
}
