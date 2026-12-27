package store

// ModelPresenceFactsForTenant is the tenant-scoped form of ModelPresenceFacts.
// It first narrows model ownership, then removes file locations whose storage
// or node is outside the tenant's read grants.
func (s *Store) ModelPresenceFactsForTenant(ids []uint, tenantID uint) (files map[uint][]ModelFile, storages map[uint]*Storage, nodes map[uint]*Node, err error) {
	if tenantID == 0 {
		return nil, nil, nil, ErrTenantContextRequired
	}
	files, storages, nodes, err = s.ModelPresenceFacts(ids)
	if err != nil || len(files) == 0 {
		return files, storages, nodes, err
	}
	var owned []Model
	if err = s.reader().Select("id").Where("id IN ? AND tenant_id = ?", ids, tenantID).Find(&owned).Error; err != nil {
		return nil, nil, nil, err
	}
	ownedModels := make(map[uint]struct{}, len(owned))
	for _, model := range owned {
		ownedModels[model.ID] = struct{}{}
	}
	for id := range files {
		if _, ok := ownedModels[id]; !ok {
			delete(files, id)
		}
	}
	storageIDs := make([]uint, 0, len(storages))
	for id := range storages {
		storageIDs = append(storageIDs, id)
	}
	allowedStorage, grantErr := s.resourceIDsForTenantAction(tenantID, ResourceTypeStorage, GrantActionRead, storageIDs...)
	if grantErr != nil {
		return nil, nil, nil, grantErr
	}
	allowedStorageSet := make(map[uint]struct{}, len(allowedStorage))
	for _, id := range allowedStorage {
		allowedStorageSet[id] = struct{}{}
	}
	nodeIDs := make([]uint, 0, len(nodes))
	for id := range nodes {
		nodeIDs = append(nodeIDs, id)
	}
	allowedNodes, grantErr := s.resourceIDsForTenantAction(tenantID, ResourceTypeNode, GrantActionRead, nodeIDs...)
	if grantErr != nil {
		return nil, nil, nil, grantErr
	}
	allowedNodeSet := make(map[uint]struct{}, len(allowedNodes))
	for _, id := range allowedNodes {
		allowedNodeSet[id] = struct{}{}
	}
	for id := range storages {
		if _, ok := allowedStorageSet[id]; !ok {
			delete(storages, id)
		}
	}
	for id := range nodes {
		if _, ok := allowedNodeSet[id]; !ok {
			delete(nodes, id)
		}
	}
	for modelID, rows := range files {
		kept := rows[:0]
		for _, row := range rows {
			if _, ok := allowedStorageSet[row.StorageID]; !ok {
				continue
			}
			if row.NodeID != 0 {
				if _, ok := allowedNodeSet[row.NodeID]; !ok {
					continue
				}
			}
			kept = append(kept, row)
		}
		files[modelID] = kept
	}
	return files, storages, nodes, nil
}

// ModelPresenceFacts reads only the requested models' file counters and the
// identities needed to count their locations. Empty slices in files preserve
// known models without copies; missing/deleted model IDs are omitted. No
// model metadata or per-node reads are needed as the visible page grows.
func (s *Store) ModelPresenceFacts(ids []uint) (files map[uint][]ModelFile, storages map[uint]*Storage, nodes map[uint]*Node, err error) {
	files, storages, nodes = map[uint][]ModelFile{}, map[uint]*Storage{}, map[uint]*Node{}
	if len(ids) == 0 {
		return
	}
	var models []Model
	if err = s.reader().Select("id").Where("id IN ?", ids).Find(&models).Error; err != nil {
		return
	}
	known := make([]uint, 0, len(models))
	for _, m := range models {
		files[m.ID] = nil
		known = append(known, m.ID)
	}
	if len(known) == 0 {
		return
	}
	var rows []ModelFile
	if err = s.reader().Where("model_id IN ?", known).Find(&rows).Error; err != nil {
		return
	}
	storageIDs, nodeIDs := map[uint]bool{}, map[uint]bool{}
	for _, file := range rows {
		files[file.ModelID] = append(files[file.ModelID], file)
		storageIDs[file.StorageID] = true
		if file.NodeID != 0 {
			nodeIDs[file.NodeID] = true
		}
	}
	if len(storageIDs) > 0 {
		ids := make([]uint, 0, len(storageIDs))
		for id := range storageIDs {
			ids = append(ids, id)
		}
		var rows []Storage
		if err = s.reader().Select("id", "type").Where("id IN ?", ids).Find(&rows).Error; err != nil {
			return
		}
		for i := range rows {
			storages[rows[i].ID] = &rows[i]
		}
	}
	if len(nodeIDs) > 0 {
		ids := make([]uint, 0, len(nodeIDs))
		for id := range nodeIDs {
			ids = append(ids, id)
		}
		var rows []Node
		if err = s.reader().Select("id").Where("id IN ?", ids).Find(&rows).Error; err != nil {
			return
		}
		for i := range rows {
			nodes[rows[i].ID] = &rows[i]
		}
	}
	return
}
