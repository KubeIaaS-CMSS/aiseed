package store

import "aiseed.ai/aiseed/internal/proto"

// LiveReadersByNode counts, per node, the live instances that read a shared
// storage's files through its mount (ADR 0099 decision 1). One query for the
// storage, grouped by node: a shared storage's files have one row with
// node_id = 0 (ADR 0034), which the partial index idx_mf_shared_path
// covers; an nfs_cache node's cache rows are local copies that do not go
// through the mount and are not counted.
func (s *Store) LiveReadersByNode(storageID uint) (map[uint]int, error) {
	return s.liveReadersByNode(storageID, nil)
}

// LiveReadersBySelectedNodes limits an execution recheck to its selected nodes.
func (s *Store) LiveReadersBySelectedNodes(storageID uint, nodeIDs []uint) (map[uint]int, error) {
	if len(nodeIDs) == 0 {
		return map[uint]int{}, nil
	}
	return s.liveReadersByNode(storageID, nodeIDs)
}

func (s *Store) liveReadersByNode(storageID uint, nodeIDs []uint) (map[uint]int, error) {
	var rows []struct {
		NodeID    uint
		Instances int
	}
	query := liveReads(s.reader())
	if len(nodeIDs) > 0 {
		query = query.Where("instances.node_id IN ?", nodeIDs)
	}
	if err := query.
		Where("model_files.storage_id = ? AND model_files.node_id = 0", storageID).
		Select("instances.node_id AS node_id, COUNT(DISTINCT instances.id) AS instances").
		Group("instances.node_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[uint]int, len(rows))
	for _, row := range rows {
		out[row.NodeID] = row.Instances
	}
	return out, nil
}

// StorageTransferUsersByNode reads only active operations that can touch this
// storage on the requested nodes. A peer source is inferred from its complete
// model files because peer rows record the selected node, not its storage.
func (s *Store) StorageTransferUsersByNode(storageID uint, nodeIDs []uint) (map[uint]int, error) {
	out := make(map[uint]int)
	if len(nodeIDs) == 0 {
		return out, nil
	}
	storage, err := s.StorageByID(storageID)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ModelFile
		PeerSource bool
	}
	err = s.reader().Model(&ModelFile{}).Select(`model_files.id, model_files.storage_id, model_files.node_id, model_files.writer_node_id,
 model_files.transfer_source_node_id, model_files.transfer_source_storage_id, model_files.acquisition,
 EXISTS (SELECT 1 FROM model_files source WHERE source.model_id = model_files.model_id AND source.storage_id = ?
 AND (source.node_id = 0 OR source.node_id = model_files.transfer_source_node_id) AND source.state IN ?) AS peer_source`,
		storageID, []string{proto.MFPresent, proto.MFRegistered}).
		Where("state IN ?", []string{proto.MFPending, proto.MFDownloading, proto.MFSyncing, proto.MFDeleting}).
		Where(`(storage_id = ? AND (node_id IN ? OR writer_node_id IN ? OR (node_id = 0 AND writer_node_id = 0)))
   OR (transfer_source_storage_id = ? AND (node_id IN ? OR writer_node_id IN ?))
   OR (acquisition = ? AND transfer_source_node_id IN ? AND EXISTS
    (SELECT 1 FROM model_files source WHERE source.model_id = model_files.model_id AND source.storage_id = ?
     AND (source.node_id = 0 OR source.node_id = model_files.transfer_source_node_id) AND source.state IN ?))`,
			storageID, nodeIDs, nodeIDs, storageID, nodeIDs, nodeIDs, proto.ModelAcquirePeer, nodeIDs, storageID, []string{proto.MFPresent, proto.MFRegistered}).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	selected := make(map[uint]bool, len(nodeIDs))
	for _, id := range nodeIDs {
		selected[id] = true
	}
	for _, row := range rows {
		users := map[uint]bool{}
		executor := row.NodeID
		if executor == 0 {
			executor = row.WriterNodeID
		}
		if row.StorageID == storageID && !(storage.Type == proto.StorageNFSCache && row.NodeID != 0) {
			if executor == 0 {
				for _, id := range nodeIDs {
					users[id] = true
				}
			} else {
				users[executor] = true
			}
		}
		if row.TransferSourceStorageID == storageID || (storage.Type == proto.StorageNFSCache && row.StorageID == storageID && row.NodeID != 0 && row.Acquisition == proto.ModelAcquireCopy) {
			users[executor] = true
		}
		if row.Acquisition == proto.ModelAcquirePeer && row.TransferSourceNodeID != 0 && row.PeerSource {
			users[row.TransferSourceNodeID] = true
		}
		for id := range users {
			if selected[id] {
				out[id]++
			}
		}
	}
	return out, nil
}

// StorageNodeStatesForNodes reads only the mount facts an execution rechecks.
func (s *Store) StorageNodeStatesForNodes(storageID uint, nodeIDs []uint) ([]StorageNodeState, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	var rows []StorageNodeState
	err := s.reader().Where("storage_id = ? AND node_id IN ?", storageID, nodeIDs).Find(&rows).Error
	return rows, err
}
