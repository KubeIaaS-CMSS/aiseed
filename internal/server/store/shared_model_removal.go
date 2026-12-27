package store

import (
	"errors"
	"path"
	"strings"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/proto"
)

// CheckSharedModelRemovalPaths rejects removal if another registered copy
// points at the same directory or an ancestor or descendant. Storage paths
// belong to a shared filesystem even when their model rows have different
// owners. The caller must not expose the conflicting row to the tenant.
func (s *Store) CheckSharedModelRemovalPaths(file ModelFile) error {
	return checkSharedModelRemovalPaths(s.db, file)
}

func checkSharedModelRemovalPaths(db *gorm.DB, file ModelFile) error {
	if file.NodeID != 0 || file.StorageID == 0 {
		return ErrStateChanged
	}
	target, err := storageRelPathClean(file.Path)
	if err != nil {
		return ErrStateChanged
	}
	var storage Storage
	if err := db.Select("id", "type", "export", "path").First(&storage, file.StorageID).Error; err != nil {
		return err
	}
	if err := checkStorageModelRemovalPaths(db, file.ID, map[uint]string{storage.ID: ""}, target); err != nil {
		return err
	}

	// Two entries may name parent/child exports even though the exact same
	// export is unique. Compare the registered paths in backing coordinates.
	// For shared directories the configured mount root is the known identity.
	var peers []Storage
	if err := db.Select("id", "type", "export", "path").Where("id <> ? AND type IN ?", storage.ID,
		[]string{proto.StorageNFS, proto.StorageNFSCache, proto.StorageSharedDir}).Find(&peers).Error; err != nil {
		return err
	}
	kind, root := sharedRemovalRoot(storage)
	if root == "" {
		return ErrStateChanged
	}
	roots := make(map[uint]string)
	for _, peer := range peers {
		peerKind, peerRoot := sharedRemovalRoot(peer)
		if peerKind == kind && peerRoot != "" && sharedModelPathsOverlap(root, peerRoot) {
			roots[peer.ID] = peerRoot
		}
	}
	return checkStorageModelRemovalPaths(db, file.ID, roots, path.Join(root, target))
}

func sharedRemovalRoot(storage Storage) (kind, root string) {
	if storage.Type == proto.StorageSharedDir {
		if path.IsAbs(storage.Path) {
			return "directory", path.Clean(storage.Path)
		}
		return "", ""
	}
	export := strings.TrimSpace(storage.Export)
	end := strings.LastIndex(export, ":/")
	if end < 1 {
		return "", ""
	}
	return "nfs:" + strings.ToLower(export[:end]), path.Clean(export[end+1:])
}

func checkStorageModelRemovalPaths(db *gorm.DB, fileID uint, roots map[uint]string, target string) error {
	if len(roots) == 0 {
		return nil
	}
	ids := make([]uint, 0, len(roots))
	for id := range roots {
		ids = append(ids, id)
	}
	var paths []struct {
		StorageID uint
		Path      string
	}
	if err := db.Model(&ModelFile{}).Select("storage_id", "path").
		Where("storage_id IN ? AND node_id = 0 AND id <> ?", ids, fileID).Find(&paths).Error; err != nil {
		return err
	}
	for _, row := range paths {
		other, err := storageRelPathClean(row.Path)
		if err == nil && sharedModelPathsOverlap(target, path.Join(roots[row.StorageID], other)) {
			return ErrStateChanged
		}
	}
	return nil
}

func sharedModelPathsOverlap(a, b string) bool {
	return a == b || strings.HasPrefix(a, strings.TrimSuffix(b, "/")+"/") ||
		strings.HasPrefix(b, strings.TrimSuffix(a, "/")+"/")
}

// Reuse the persisted deletion state to keep new references out of a
// directory while its owner waits for the agent's receipt or restarts.
func checkPendingSharedRemoval(db *gorm.DB, ref FileRef, rel string) error {
	target, err := storageRelPathClean(rel)
	if err != nil {
		return nil // no usable shared path
	}
	var pending []struct {
		Path      string
		StorageID uint
		Type      string
		Export    string
		Root      string
	}
	if err := db.Model(&ModelFile{}).
		Select("model_files.path, model_files.storage_id, storages.type, storages.export, storages.path AS root").
		Joins("JOIN storages ON storages.id = model_files.storage_id").
		Where("model_files.state = ? AND model_files.node_id = 0 AND NOT (model_files.storage_id = ? AND model_files.model_id = ?)",
			proto.MFDeleting, ref.StorageID, ref.ModelID).
		Find(&pending).Error; err != nil || len(pending) == 0 {
		return err
	}
	var storage Storage
	var targetKind, targetRoot string
	for _, deletion := range pending {
		other, err := storageRelPathClean(deletion.Path)
		if err != nil {
			continue
		}
		if deletion.StorageID == ref.StorageID {
			if sharedModelPathsOverlap(target, other) {
				return ErrCacheDeletionPending
			}
			continue
		}
		if storage.ID == 0 {
			err := db.Select("id", "type", "export", "path").First(&storage, ref.StorageID).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			targetKind, targetRoot = sharedRemovalRoot(storage)
		}
		kind, root := sharedRemovalRoot(Storage{Type: deletion.Type, Export: deletion.Export, Path: deletion.Root})
		if kind == targetKind && root != "" && targetRoot != "" &&
			sharedModelPathsOverlap(path.Join(targetRoot, target), path.Join(root, other)) {
			return ErrCacheDeletionPending
		}
	}
	return nil
}
