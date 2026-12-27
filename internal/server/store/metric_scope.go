package store

// MetricNodesForTenant resolves only the nodes named in a metrics response.
// A node grant does not override a narrower set of visible devices.
func (s *Store) MetricNodesForTenant(tenantID uint, uuids []string) (map[string]Node, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	if len(uuids) == 0 {
		return nil, nil
	}
	var nodes []Node
	if err := s.reader().Select("id", "uuid", "name", "hostname").Where("uuid IN ?", uuids).Find(&nodes).Error; err != nil {
		return nil, err
	}
	if len(nodes) == 0 {
		return nil, nil
	}
	ids := make([]uint, 0, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.ID)
	}
	readable, err := s.resourceIDsForTenantAction(tenantID, ResourceTypeNode, GrantActionRead, ids...)
	if err != nil || len(readable) == 0 {
		return nil, err
	}
	var cards []GPU
	if err := s.reader().Select("id", "node_id", "uuid", "index").Where("node_id IN ?", readable).Find(&cards).Error; err != nil {
		return nil, err
	}
	byID := make(map[uint][]GPU, len(readable))
	for _, id := range readable {
		byID[id] = nil
	}
	for _, card := range cards {
		byID[card.NodeID] = append(byID[card.NodeID], card)
	}
	visible := nodes[:0]
	for _, node := range nodes {
		if gpus, ok := byID[node.ID]; ok {
			node.GPUs = gpus
			visible = append(visible, node)
		}
	}
	if err := s.filterTenantCards(visible, cards, tenantID, GrantActionRead); err != nil {
		return nil, err
	}
	out := make(map[string]Node, len(visible))
	for _, node := range visible {
		out[node.UUID] = node
	}
	return out, nil
}

// MetricBenchmarksForTenant returns run IDs only; a metrics query never needs
// the benchmark target credentials or request payload.
func (s *Store) MetricBenchmarksForTenant(tenantID uint, ids []uint) (map[uint]bool, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var found []uint
	if err := s.reader().Model(&BenchmarkRun{}).Where("tenant_id = ? AND id IN ?", tenantID, ids).Pluck("id", &found).Error; err != nil {
		return nil, err
	}
	out := make(map[uint]bool, len(found))
	for _, id := range found {
		out[id] = true
	}
	return out, nil
}
