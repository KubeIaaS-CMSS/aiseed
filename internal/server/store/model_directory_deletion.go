package store

import (
	"errors"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/auth"
)

// AdoptedDirectory identifies files whose removal requires a fresh directory
// inspection, rather than unconditional cleanup of a managed download/cache.
func (m ModelFile) AdoptedDirectory() bool {
	return m.Acquisition == proto.ModelAcquireRegistered || m.Acquisition == proto.ModelAcquireImported
}

// HasDirectoryDeletionIntent distinguishes the authoritative directory from
// individual cache evictions. Shared directories persist their executor.
func (m ModelFile) HasDirectoryDeletionIntent() bool {
	return m.State == proto.MFDeleting && m.TransferID != "" &&
		((m.NodeID == 0 && m.WriterNodeID != 0) || (m.NodeID != 0 && m.AdoptedDirectory()))
}

// DirectoryDeletionTarget snapshots the selected executor and shared root
// before inspection. Shared configuration is compared in the intent transaction;
// once committed, the pending deletion fences changes to its effective path.
type DirectoryDeletionTarget struct {
	NodeID   uint
	Storage  Storage
	Root     string
	TenantID uint // Recheck request grants at the same boundary as the intent.
}

// BeginDirectoryDeletion withdraws the inspected directory and its current
// caches atomically, before any remote mutation. The caller holds its resource
// reservation; subsequent readers also see the durable deleting states.
func (s *Store) BeginDirectoryDeletion(expected ModelFile, target DirectoryDeletionTarget) (*ModelFile, error) {
	if target.NodeID == 0 || (expected.NodeID != 0 && (!expected.AdoptedDirectory() || expected.NodeID != target.NodeID)) {
		return nil, ErrStateChanged
	}
	if expected.State == proto.MFDeleting {
		current, err := s.ModelFileByID(expected.ID)
		if err != nil {
			return nil, err
		}
		if !sameModelFileIdentity(expected, *current) || !current.HasDirectoryDeletionIntent() {
			return nil, ErrStateChanged
		}
		return current, nil
	}
	var changed []uint
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if expected.NodeID == 0 {
			if err := checkDirectoryDeletionTarget(tx, expected.StorageID, target); err != nil {
				return err
			}
		}
		current, err := inspectedModelFile(tx, expected)
		if err != nil {
			return err
		}
		rows := []ModelFile{*current}
		if current.NodeID == 0 {
			if err := checkSharedModelRemovalPaths(tx, *current); err != nil {
				return err
			}
			if err := tx.Where("model_id = ? AND storage_id = ?", current.ModelID, current.StorageID).Find(&rows).Error; err != nil {
				return err
			}
			if target.TenantID != 0 {
				if err := checkSharedDirectoryDeletionGrants(tx, target, current.ID, rows); err != nil {
					return err
				}
			}
		}
		for _, row := range rows {
			updates := map[string]any{"state": proto.MFDeleting, "transfer_id": auth.NewUUID(), "rate_bps": 0}
			if row.NodeID == 0 {
				updates["writer_node_id"] = target.NodeID
			}
			result := tx.Model(&ModelFile{}).Where("id = ? AND state = ? AND path = ? AND COALESCE(transfer_id, '') = ?", row.ID, row.State, row.Path, row.TransferID).Updates(updates)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrStateChanged
			}
			if err := beginModelFileQuotaReleaseTx(tx, &row); err != nil {
				return err
			}
			changed = append(changed, row.ID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, id := range changed {
		s.publishModelFile(id, proto.MFDeleting)
	}
	return s.ModelFileByID(expected.ID)
}

// PendingDirectoryDeletions is read once on controller startup. Events and
// retries thereafter name one exact row; heartbeat traffic never scans it.
func (s *Store) PendingDirectoryDeletions() ([]ModelFile, error) {
	var rows []ModelFile
	err := s.db.Where("state = ? AND transfer_id <> '' AND ((node_id = 0 AND writer_node_id <> 0) OR (node_id <> 0 AND acquisition IN ?))",
		proto.MFDeleting, []string{proto.ModelAcquireRegistered, proto.ModelAcquireImported}).Order("id asc").Find(&rows).Error
	return rows, err
}

func (s *Store) DirectoryDeletionCaches(row ModelFile) ([]ModelFile, error) {
	if row.NodeID != 0 {
		return nil, nil
	}
	var rows []ModelFile
	err := s.db.Where("model_id = ? AND storage_id = ? AND node_id <> 0", row.ModelID, row.StorageID).Order("id asc").Find(&rows).Error
	for _, cache := range rows {
		if cache.State != proto.MFDeleting || cache.TransferID == "" {
			return nil, ErrStateChanged
		}
	}
	return rows, err
}

// CompleteDirectoryDeletion consumes only the exact acknowledged intent. All
// node caches must have been acknowledged before the shared row can disappear.
func (s *Store) CompleteDirectoryDeletion(expected ModelFile) error {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var current ModelFile
		err := tx.First(&current, expected.ID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.State != proto.MFDeleting || current.TransferID == "" || !sameModelFileIdentity(current, expected) || current.WriterNodeID != expected.WriterNodeID {
			return ErrStateChanged
		}
		if current.NodeID == 0 {
			var count int64
			if err := tx.Model(&ModelFile{}).Where("model_id = ? AND storage_id = ? AND node_id <> 0", current.ModelID, current.StorageID).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return ErrCacheDeletionPending
			}
		}
		result := tx.Where("state = ? AND transfer_id = ? AND path = ?", proto.MFDeleting, current.TransferID, current.Path).Delete(&current)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrStateChanged
		}
		return releaseModelFileQuotaTx(tx, &current)
	})
	if err == nil {
		s.publishModelFile(expected.ID, "deleted")
	}
	return err
}

// A shared deletion also fences node caches created after its node snapshot.
func checkSharedDirectoryDeletion(db *gorm.DB, ref FileRef) error {
	if ref.NodeID == 0 {
		return nil
	}
	var count int64
	if err := db.Model(&ModelFile{}).Where("model_id = ? AND storage_id = ? AND node_id = 0 AND state = ?", ref.ModelID, ref.StorageID, proto.MFDeleting).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrCacheDeletionPending
	}
	return nil
}

// Identity changes must not turn an unresolved adopted removal into an
// unconditional cache task, or redirect its persisted executor/source.
func (s *Store) updateModelFileIdentity(ref FileRef, id uint, updates map[string]any) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		query := tx.Model(&ModelFile{})
		if id != 0 {
			query = query.Where("id = ?", id)
		} else {
			query = refQuery(query, ref)
		}
		if err := checkNoCacheDeletion(query.Session(&gorm.Session{})); err != nil {
			return err
		}
		return query.Updates(updates).Error
	})
}
