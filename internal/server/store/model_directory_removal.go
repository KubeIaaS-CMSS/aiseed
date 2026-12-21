package store

import (
	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/modelmeta"
)

// DirectoryRemoval resolves only this intent's fixed executor and withdrawn
// caches. Completion callbacks retain the exact row/token/path snapshots; the
// protocol runner never sees entities, a database handle or a generic updater.
func (s *Store) DirectoryRemoval(row ModelFile) (modelmeta.DirectoryRemoval, error) {
	var op modelmeta.DirectoryRemoval
	if row.State != proto.MFDeleting || row.TransferID == "" || !row.AdoptedDirectory() {
		return op, ErrStateChanged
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
		op.Caches = append(op.Caches, modelmeta.DirectoryCacheRemoval{NodeUUID: node.UUID, Path: cache.Path, EvictionID: cache.TransferID, Complete: func() error { return s.CompleteCacheDeletion(&cache) }})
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
		storage, err := s.StorageByID(row.StorageID)
		if err != nil {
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
