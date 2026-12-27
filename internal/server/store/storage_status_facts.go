package store

// StorageStatusFacts is the read-only input for fleet mount status. It reads
// each table once, avoiding a query per storage in overview projections.
type StorageStatusFacts struct {
	Storages []Storage
	Nodes    []Node
	Targets  map[uint][]StorageNode
	States   map[uint]map[uint]StorageNodeState
}

func (s *Store) StorageStatusFacts() (StorageStatusFacts, error) {
	out := StorageStatusFacts{Targets: map[uint][]StorageNode{}, States: map[uint]map[uint]StorageNodeState{}}
	var err error
	if out.Storages, err = s.ListStorages(); err != nil {
		return out, err
	}
	if out.Nodes, err = s.NodesForStorageStatus(); err != nil {
		return out, err
	}
	var targets []StorageNode
	if err = s.reader().Order("id asc").Find(&targets).Error; err != nil {
		return out, err
	}
	for _, target := range targets {
		out.Targets[target.StorageID] = append(out.Targets[target.StorageID], target)
	}
	for id, rows := range out.Targets {
		out.Targets[id] = canonicalStorageNodes(rows)
	}
	var states []StorageNodeState
	if err = s.reader().Find(&states).Error; err != nil {
		return out, err
	}
	for _, state := range states {
		if out.States[state.StorageID] == nil {
			out.States[state.StorageID] = map[uint]StorageNodeState{}
		}
		out.States[state.StorageID][state.NodeID] = state
	}
	return out, nil
}

// StorageStatusFactsForTenant returns the same batched mount facts restricted
// to storages and nodes visible to one tenant.  Storage status rows are shared
// platform observations, but exposing the complete target/node matrix from a
// tenant request would reveal another tenant's grants and mount topology.
func (s *Store) StorageStatusFactsForTenant(tenantID uint) (StorageStatusFacts, error) {
	if tenantID == 0 {
		return StorageStatusFacts{}, ErrTenantContextRequired
	}
	all, err := s.StorageStatusFacts()
	if err != nil {
		return StorageStatusFacts{}, err
	}
	storages, err := s.ListStoragesForTenant(tenantID)
	if err != nil {
		return StorageStatusFacts{}, err
	}
	nodes, err := s.FleetNodesForTenant(tenantID)
	if err != nil {
		return StorageStatusFacts{}, err
	}
	storageIDs := make(map[uint]bool, len(storages))
	for _, row := range storages {
		storageIDs[row.ID] = true
	}
	nodeIDs := make(map[uint]bool, len(nodes))
	for _, row := range nodes {
		nodeIDs[row.ID] = true
	}
	out := StorageStatusFacts{Targets: map[uint][]StorageNode{}, States: map[uint]map[uint]StorageNodeState{}}
	for _, row := range all.Storages {
		if storageIDs[row.ID] {
			out.Storages = append(out.Storages, row)
		}
	}
	for _, row := range all.Nodes {
		if nodeIDs[row.ID] {
			out.Nodes = append(out.Nodes, row)
		}
	}
	for storageID, rows := range all.Targets {
		if !storageIDs[storageID] {
			continue
		}
		for _, row := range rows {
			if nodeIDs[row.NodeID] {
				out.Targets[storageID] = append(out.Targets[storageID], row)
			}
		}
		out.Targets[storageID] = canonicalStorageNodes(out.Targets[storageID])
	}
	for storageID, states := range all.States {
		if !storageIDs[storageID] {
			continue
		}
		for nodeID, state := range states {
			if nodeIDs[nodeID] {
				if out.States[storageID] == nil {
					out.States[storageID] = map[uint]StorageNodeState{}
				}
				out.States[storageID][nodeID] = state
			}
		}
	}
	return out, nil
}
