package store

import (
	"path/filepath"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/modelmeta"
)

// DirectoryRemoval resolves only this intent's fixed executor and withdrawn
// caches. Completion callbacks retain the exact row/token/path snapshots; the
// protocol runner never sees entities, a database handle or a generic updater.
func (s *Store) DirectoryRemoval(row ModelFile) (modelmeta.DirectoryRemoval, error) {
	var op modelmeta.DirectoryRemoval
	if !row.HasDirectoryDeletionIntent() {
		return op, ErrStateChanged
	}
	var storage *Storage
	if row.NodeID == 0 {
		var err error
		storage, err = s.StorageByID(row.StorageID)
		if err != nil {
			return op, err
		}
	}
	caches, err := s.DirectoryDeletionCaches(row)
	if err != nil {
		return op, err
	}
	for _, cache := range caches {
		node, err := s.NodeByID(cache.NodeID)
		if err != nil {
			return op, err
		}
		cachePath := cache.Path
		if !filepath.IsAbs(cachePath) {
			// Before the first agent report, a cache row names a path
			// relative to this node's cache root, not its models root.
			eff, applies, err := s.EffectiveStorageForNode(storage, node)
			if err != nil {
				return op, err
			}
			var valid bool
			cachePath, valid = SharedHostPath(eff.CachePath, cachePath)
			if !applies || !valid || !filepath.IsAbs(cachePath) {
				return op, ErrStateChanged
			}
		}
		op.Caches = append(op.Caches, modelmeta.DirectoryCacheRemoval{NodeUUID: node.UUID, Path: cachePath, EvictionID: cache.TransferID, Complete: func() error { return s.CompleteCacheDeletion(&cache) }})
	}
	executor := row.NodeID
	if executor == 0 {
		executor = row.WriterNodeID
	}
	node, err := s.NodeByID(executor)
	if err != nil {
		return op, err
	}
	op.NodeUUID = node.UUID
	op.Params = proto.DirectoryRemoveParams{DeletionID: row.TransferID, Path: row.Path}
	if row.NodeID == 0 {
		if err := s.CheckSharedModelRemovalPaths(row); err != nil {
			return op, err
		}
		eff, applies, err := s.EffectiveStorageForNode(storage, node)
		if err != nil {
			return op, err
		}
		path, valid := SharedHostPath(eff.Path, row.Path)
		if !applies || !valid {
			return op, ErrStateChanged
		}
		op.Params.Path = path
		op.Params.StorageID = row.StorageID
		op.Params.RelPath = row.Path
	}
	op.Complete = func() error { return s.CompleteDirectoryDeletion(row) }
	return op, nil
}
