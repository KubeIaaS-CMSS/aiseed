package deployment

import (
	"context"
	"errors"
	"fmt"
	"time"

	"aiseed.ai/aiseed/internal/server/netplan"
	"aiseed.ai/aiseed/internal/server/network"
	"aiseed.ai/aiseed/internal/server/nodelabel"
	"aiseed.ai/aiseed/internal/server/planning"
	"aiseed.ai/aiseed/internal/server/store"
)

// ResumeScheduling validates placement without taking capacity or changing
// desired state. The controller takes capacity and checks grants again at launch.
func (s *Service) ResumeScheduling(ctx context.Context, tenantID, id uint, event store.AuditEvent) error {
	return s.d.Store.ResumeDeploymentScheduling(ctx, tenantID, id, event, checkResumePlacement)
}

func checkResumePlacement(st *store.Store, dep *store.Deployment) error {
	reqs, err := st.DeploymentRequirements(dep.ID)
	if err != nil {
		return err
	}
	placement, err := planning.ParsePlacement(dep.Placement)
	if err != nil {
		return fmt.Errorf("%w: invalid stored placement", store.ErrDeploymentGrantPlacement)
	}
	if dep.SaveToStorageID != 0 {
		allowed, err := st.TenantHasResourceAction(dep.TenantID, store.ResourceTypeStorage, dep.SaveToStorageID, store.GrantActionUse, time.Now().UTC())
		if err != nil {
			return err
		}
		if !allowed {
			return store.ErrDeploymentGrantPlacement
		}
	}
	rows, err := resumePlacementNodes(st, dep, reqs, placement)
	if err != nil {
		return err
	}
	networks := network.New(st, network.StoreCatalog{Store: st})
	resolved, err := networks.Resolve(rows)
	if err != nil {
		return err
	}
	facts := planning.LoadNodeFacts(st, func([]store.Node) (netplan.Resolution, error) { return resolved, nil }, rows, reqs)
	facts.Networks = resolved
	candidates := make([]store.Node, 0, len(rows))
	byUUID := make(map[string]*store.Node, len(rows))
	for i := range rows {
		node := &rows[i]
		if !node.Scheduling.TakesReplicas() || planning.MatchRequirements(node, facts, reqs) != nil {
			continue
		}
		// External processes, other instances and reservations can make a
		// suitable card busy today. None changes the allowed placement.
		for i := range node.GPUs {
			node.GPUs[i].ForeignProcesses = ""
		}
		candidates = append(candidates, *node)
		byUUID[node.UUID] = node
	}
	if placement.PD != nil {
		return checkResumePD(st, dep, placement.PD, candidates, byUUID, facts, networks)
	}
	spec, err := planning.DeploymentParallelism(dep, placement)
	if err != nil {
		return fmt.Errorf("%w: invalid stored parallelism", store.ErrDeploymentGrantPlacement)
	}
	perRank, err := spec.GPUsPerNode()
	if err != nil {
		return fmt.Errorf("%w: invalid stored parallelism", store.ErrDeploymentGrantPlacement)
	}
	if dep.NNodes <= 1 {
		_, pinned := planning.PinnedNode(reqs)
		for i := range candidates {
			if resumeRankFits(&candidates[i], max(perRank, 1), placement.GPUIndexes, pinned) {
				return nil
			}
		}
		return store.ErrDeploymentGrantPlacement
	}
	if dep.UnitsAuto {
		groups, _ := planning.SuggestUnitGroups(planning.UnitSuggestFacts{
			Nodes: candidates, Facts: facts, Ranks: dep.NNodes, PerRank: perRank,
		})
		if len(groups) != 0 {
			return nil
		}
		return store.ErrDeploymentGrantPlacement
	}
	units := placement.Units
	if len(units) == 0 {
		uuids, err := resumeStoredNodeUUIDs(st, dep)
		if err != nil {
			return err
		}
		units = planning.ReplicaUnitsOf(dep, uuids)
	}
	for _, unit := range units {
		rows := resumeFixedRanks(unit, byUUID, dep.NNodes, perRank)
		if len(rows) == 0 {
			return store.ErrDeploymentGrantPlacement
		}
		if _, err := netplan.ComputeGroup(network.Nodes(rows), resolved); err != nil {
			return store.ErrDeploymentGrantPlacement
		}
	}
	if len(units) == 0 {
		return store.ErrDeploymentGrantPlacement
	}
	return nil
}

func resumePlacementNodes(st *store.Store, dep *store.Deployment, reqs nodelabel.Requirements, placement planning.Placement) ([]store.Node, error) {
	switch {
	case placement.PD == nil && dep.NNodes <= 1 && len(reqs[nodelabel.KeyNode]) > 0:
		return st.NodesByUUIDForTenant(reqs[nodelabel.KeyNode], dep.TenantID)
	case !dep.UnitsAuto && placement.PD != nil:
		mode, err := planning.ValidateRunningPD(placement.PD, dep.Engine)
		if err != nil {
			return nil, store.ErrDeploymentGrantPlacement
		}
		return st.NodesByUUIDForTenant(placement.PD.NodeUUIDs(mode), dep.TenantID)
	case !dep.UnitsAuto && dep.NNodes > 1:
		uuids := planning.ReplicaUnitNodes(placement.Units)
		if len(uuids) == 0 {
			var err error
			uuids, err = resumeStoredNodeUUIDs(st, dep)
			if err != nil {
				return nil, err
			}
		}
		return st.NodesByUUIDForTenant(uuids, dep.TenantID)
	default:
		return st.FreshFleetNodesForTenantAction(dep.TenantID, store.GrantActionUse)
	}
}

func resumeStoredNodeUUIDs(st *store.Store, dep *store.Deployment) ([]string, error) {
	ids, err := dep.StoredNodeIDs()
	if err != nil {
		return nil, store.ErrDeploymentGrantPlacement
	}
	if len(ids) == 0 {
		ids = []uint{dep.NodeID}
	}
	uuids := make([]string, 0, len(ids))
	for _, id := range ids {
		node, err := st.NodeByID(id)
		if errors.Is(err, store.ErrNotFound) {
			return nil, store.ErrDeploymentGrantPlacement
		}
		if err != nil {
			return nil, err
		}
		uuids = append(uuids, node.UUID)
	}
	return uuids, nil
}

func resumeFixedRanks(unit planning.PDUnit, byUUID map[string]*store.Node, ranks, perRank int) []store.Node {
	if len(unit.Followers)+1 != ranks {
		return nil
	}
	seen := make(map[string]bool, ranks)
	rows := make([]store.Node, 0, ranks)
	for _, rank := range unit.Ranks() {
		node := byUUID[rank.NodeUUID]
		if seen[rank.NodeUUID] || !resumeRankFits(node, perRank, rank.GPUIndexes, true) {
			return nil
		}
		seen[rank.NodeUUID] = true
		rows = append(rows, *node)
	}
	return rows
}

func checkResumePD(st *store.Store, dep *store.Deployment, pd *planning.PDPlacement, candidates []store.Node, byUUID map[string]*store.Node, facts planning.NodeFacts, networks *network.Service) error {
	mode, err := planning.ValidateRunningPD(pd, dep.Engine)
	if err != nil {
		return store.ErrDeploymentGrantPlacement
	}
	oldNodes := pd.NodeUUIDs(mode)
	checkNetwork := func(rows []store.Node) error {
		group, err := networks.ComputeGroup(rows)
		group, err = planning.PDGroup(rows, group, err)
		if err != nil {
			return err
		}
		return planning.CheckPDNetwork(mode, rows, group, dep.Sleepable)
	}
	var members []store.Node
	if dep.UnitsAuto {
		// Auto repick replaces ranks within the configured PD compute network.
		// Historical nodes supply its network and architecture, never grants.
		members, err = st.NodesByUUID(oldNodes)
		if err != nil {
			return err
		}
	} else {
		for _, uuid := range oldNodes {
			if byUUID[uuid] == nil {
				return store.ErrDeploymentGrantPlacement
			}
			members = append(members, *byUUID[uuid])
		}
	}
	if len(members) == 0 || len(members) != len(oldNodes) || checkNetwork(members) != nil {
		return store.ErrDeploymentGrantPlacement
	}
	if !dep.UnitsAuto {
		if _, err := planning.ValidatePDNodes(pd, mode, byUUID, false); err != nil {
			return store.ErrDeploymentGrantPlacement
		}
	}
	historical := map[string]*store.Node{}
	for i := range members {
		historical[members[i].UUID] = &members[i]
	}
	historicalNetworks, err := networks.Resolve(members)
	if err != nil {
		return err
	}
	for _, role := range mode.Roles {
		for _, unit := range pd.Units(role) {
			ranks := unit.Ranks()
			need, err := pd.Parallelism(role, unit).GPUsPerNode()
			if err != nil {
				return store.ErrDeploymentGrantPlacement
			}
			need = max(need, 1)
			if len(resumeFixedRanks(unit, byUUID, len(ranks), need)) != 0 {
				continue
			}
			if !dep.UnitsAuto {
				return store.ErrDeploymentGrantPlacement
			}
			lead := historical[unit.NodeUUID]
			if lead == nil {
				return store.ErrDeploymentGrantPlacement
			}
			compute, ok := historicalNetworks.For(lead.ID, netplan.RoleCompute)
			if !ok {
				return store.ErrDeploymentGrantPlacement
			}
			groups, _ := planning.SuggestUnitGroups(planning.UnitSuggestFacts{
				Nodes: candidates, Facts: facts, Ranks: len(ranks), PerRank: need, PeerMemory: mode.PeerMemory,
			})
			matches := false
			for _, group := range groups {
				if group.Network.ID == compute.Network.ID && group.Arch == planning.NodeArch(lead) {
					matches = true
					break
				}
			}
			if !matches {
				return store.ErrDeploymentGrantPlacement
			}
		}
	}
	return nil
}

func resumeRankFits(node *store.Node, count int, indexes []int, pinned bool) bool {
	if node == nil || planning.FreeHealthyGPUs(node, nil) < count {
		return false
	}
	if pinned {
		for _, idx := range indexes {
			if card, ok := node.GPUByIndex(idx); !ok || !card.CanTakeWork() {
				return false
			}
		}
	}
	return true
}
