package store

import (
	"time"

	"gorm.io/gorm"
)

func checkSharedDirectoryDeletionGrants(tx *gorm.DB, target DirectoryDeletionTarget, fileID uint, rows []ModelFile) error {
	snapshot := &Store{db: tx}
	if _, err := snapshot.ModelFileByIDForTenant(fileID, target.TenantID); err != nil {
		return err
	}
	now := time.Now().UTC()
	requireManage := func(kind string, id uint) error {
		ok, err := snapshot.TenantHasResourceAction(target.TenantID, kind, id, GrantActionManage, now)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		return nil
	}
	if err := requireManage(ResourceTypeStorage, target.Storage.ID); err != nil {
		return err
	}
	if err := requireManage(ResourceTypeNode, target.NodeID); err != nil {
		return err
	}
	for _, row := range rows {
		if row.NodeID != 0 && row.NodeID != target.NodeID {
			if err := requireManage(ResourceTypeNode, row.NodeID); err != nil {
				return err
			}
		}
	}
	return nil
}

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
