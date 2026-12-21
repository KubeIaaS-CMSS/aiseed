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
