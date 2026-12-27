package store

import (
	"encoding/json"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/pkg/topoparse"
)

// parseTopoJSON parses accelerator topology output and returns the serialized
// topoparse.Topology (empty on failure — best-effort).
func parseTopoJSON(raw string, reported ...[]proto.GPUInfo) string {
	topo, err := topoparse.ParseAuto(raw)
	if err != nil || topo == nil {
		return ""
	}
	if len(reported) > 0 {
		numaByIndex := make(map[int]int, len(reported[0]))
		for _, g := range reported[0] {
			numaByIndex[g.Index] = g.NUMANode
		}
		topo.NUMAGroups = map[int][]int{}
		for i := range topo.GPUs {
			if numa, ok := numaByIndex[topo.GPUs[i].Index]; ok {
				topo.GPUs[i].NUMANode = numa
			}
			if topo.GPUs[i].NUMANode >= 0 {
				topo.NUMAGroups[topo.GPUs[i].NUMANode] = append(topo.NUMAGroups[topo.GPUs[i].NUMANode], topo.GPUs[i].Index)
			}
		}
	}
	b, err := json.Marshal(topo)
	if err != nil {
		return ""
	}
	return string(b)
}

// NodeTopology returns the parsed topology for a node, or nil if none stored.
func (s *Store) NodeTopology(nodeID uint) *topoparse.Topology {
	var n Node
	if err := s.db.Select("topo_json").First(&n, nodeID).Error; err != nil {
		return nil
	}
	if n.TopoJSON == "" {
		return nil
	}
	var t topoparse.Topology
	if err := json.Unmarshal([]byte(n.TopoJSON), &t); err != nil {
		return nil
	}
	return &t
}

// NodeCardLayoutsForTenant bounds topology sampling as before, but only
// granted card names participate in fast-link estimates.
func (s *Store) NodeCardLayoutsForTenant(nodeIDs []uint, tenantID uint) (map[uint]NodeCardLayout, error) {
	query, err := s.tenantGPUQuery(tenantID, GrantActionRead)
	if err != nil {
		return nil, err
	}
	layouts := make(map[uint]NodeCardLayout)
	if len(nodeIDs) == 0 {
		return layouts, nil
	}
	var cards []GPU
	if err := query.Table("gpus AS g").Select("g.node_id, g.\"index\", g.name").Where("g.node_id IN ?", nodeIDs).Find(&cards).Error; err != nil {
		return nil, err
	}
	visible := make(map[uint]map[int]bool)
	var permitted []uint
	for _, card := range cards {
		if visible[card.NodeID] == nil {
			visible[card.NodeID] = make(map[int]bool)
			permitted = append(permitted, card.NodeID)
			layouts[card.NodeID] = NodeCardLayout{Names: make(map[int]string)}
		}
		visible[card.NodeID][card.Index] = true
		layouts[card.NodeID].Names[card.Index] = card.Name
	}
	if len(permitted) == 0 {
		return layouts, nil
	}
	var nodes []Node
	if err := s.reader().Select("id", "topo_json").Where("id IN ?", permitted).Find(&nodes).Error; err != nil {
		return nil, err
	}
	for _, node := range nodes {
		if node.TopoJSON == "" {
			continue
		}
		var topology topoparse.Topology
		if json.Unmarshal([]byte(node.TopoJSON), &topology) == nil {
			layout := layouts[node.ID]
			layout.Topology = projectTopology(topology, visible[node.ID])
			layouts[node.ID] = layout
		}
	}
	return layouts, nil
}

// NodeTopologyForTenant projects interconnect evidence onto exactly the cards
// visible through the current node and device grants. Platform topology is
// never returned wholesale merely because one card was granted.
func (s *Store) NodeTopologyForTenant(uuid string, tenantID uint) (*topoparse.Topology, error) {
	node, err := s.NodeWithGPUsForTenant(uuid, tenantID, GrantActionRead)
	if err != nil {
		return nil, err
	}
	if node.TopoJSON == "" {
		return nil, nil
	}
	var topology topoparse.Topology
	if err := json.Unmarshal([]byte(node.TopoJSON), &topology); err != nil {
		return nil, nil
	}
	visible := make(map[int]bool, len(node.GPUs))
	for _, gpu := range node.GPUs {
		visible[gpu.Index] = true
	}
	return projectTopology(topology, visible), nil
}

func projectTopology(topology topoparse.Topology, visible map[int]bool) *topoparse.Topology {
	out := &topoparse.Topology{NUMAGroups: map[int][]int{}}
	var positions []int
	for pos, gpu := range topology.GPUs {
		if visible[gpu.Index] {
			out.GPUs = append(out.GPUs, gpu)
			positions = append(positions, pos)
		}
	}
	for _, row := range positions {
		links := make([]topoparse.Link, len(positions))
		for col, original := range positions {
			if row < len(topology.Matrix) && original < len(topology.Matrix[row]) {
				links[col] = topology.Matrix[row][original]
			}
		}
		out.Matrix = append(out.Matrix, links)
	}
	out.FastCliques = visibleCliques(topology.FastCliques, visible)
	out.NVLinkCliques = visibleCliques(topology.NVLinkCliques, visible)
	for numa, indexes := range topology.NUMAGroups {
		for _, index := range indexes {
			if visible[index] {
				out.NUMAGroups[numa] = append(out.NUMAGroups[numa], index)
			}
		}
	}
	return out
}

func visibleCliques(cliques [][]int, visible map[int]bool) [][]int {
	var out [][]int
	for _, clique := range cliques {
		var indexes []int
		for _, index := range clique {
			if visible[index] {
				indexes = append(indexes, index)
			}
		}
		if len(indexes) > 0 {
			out = append(out, indexes)
		}
	}
	return out
}
