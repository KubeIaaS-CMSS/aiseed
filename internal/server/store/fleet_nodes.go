package store

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// fleetNodesReportWindow is how often routine reports alone (an agent's
	// status report, a heartbeat) may rebuild the node snapshot. Every agent
	// reports once a minute, so a thousand nodes make ~17 reports a second:
	// rebuilding on each would be no snapshot at all. 2 s is the controller's
	// own status window (controller/node_status.go).
	fleetNodesReportWindow = 2 * time.Second
	// fleetNodesMaxAge is how long the snapshot is kept with no change
	// announced: a write that announces nothing (another process, a heartbeat
	// that fell inside every window) is seen this late at most.
	fleetNodesMaxAge = 10 * time.Second
)

// fleetNodeCache is FleetNodes' snapshot and what it was built from.
type fleetNodeCache struct {
	// enabled is set by EnableFleetNodeSnapshot; until then FleetNodes reads
	// the fleet every time.
	enabled atomic.Bool
	// changes counts node changes that must be seen by the next read (every
	// node event but a routine report, and the writes that announce nothing
	// but are shown); reports counts routine reports and heartbeats.
	changes, reports atomic.Uint64
	// Hostnames affect search but do not invalidate the scheduling snapshot.
	displayNames atomic.Uint64
	// rebuilds counts rebuilds that started, so a read can tell whether the
	// rebuild it waited behind began after it arrived.
	rebuilds atomic.Uint64

	mu  sync.Mutex
	now func() time.Time
	// rows were read at started, when changes and reports read changesAt and
	// reportsAt.
	rows                                 []Node
	ok                                   bool
	started                              time.Time
	changesAt, reportsAt, displayNamesAt uint64
}

// EnableFleetNodeSnapshot turns FleetNodes' snapshot on; now is its clock
// (nil is time.Now). The server switches it on; a store opened for a test or
// a one-shot command reads the fleet on every FleetNodes call, so a test that
// writes the database directly reads what it wrote.
func (s *Store) EnableFleetNodeSnapshot(now func() time.Time) {
	c := &s.fleetNodes
	c.mu.Lock()
	defer c.mu.Unlock()
	if now == nil {
		now = time.Now
	}
	c.now = now
	c.enabled.Store(true)
}

// FleetNodes is ListNodes - every node, its cards and credential flag,
// newest first - read from a snapshot shared by every caller once the
// snapshot is on. Each caller gets its own copy, which it may sort or change.
//
// The snapshot is rebuilt on the next read after any node change a node event
// announces, so a page reloaded after a rename, a cordon or a delete shows it,
// and after a status report that changed what placement decides on (a card's
// health or set, a process outside the platform on a card, the runtime,
// partition or network facts: UpdateNodeStatus); after other routine reports
// only once per fleetNodesReportWindow (disk usage among them, which moves on
// every report); and at least every fleetNodesMaxAge for writes that announce
// nothing. Reads are
// serialized, so readers that miss together share one rebuild: those that
// waited behind it take its rows unless a change landed meanwhile.
func (s *Store) FleetNodes() ([]Node, error) {
	c := &s.fleetNodes
	if !c.enabled.Load() {
		return s.ListNodes()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	arrived := c.now()
	if c.fresh(arrived) {
		return cloneNodes(c.rows), nil
	}
	if err := s.rebuildFleetNodes(arrived); err != nil {
		return nil, err
	}
	return cloneNodes(c.rows), nil
}

// FreshFleetNodes refreshes the shared fleet snapshot before returning it.
// Explicit user list/facet reads must see committed rows from other processes
// immediately; the controller and monitor retain FleetNodes' report window.
// Reusing the same rebuild and lock also makes those subsequent cached reads
// observe this inventory. Before snapshots are enabled, the clock is time.Now.
//
// Reads that arrive while another read is rebuilding share that rebuild
// instead of queueing one fleet query each: a burst of requests that hit at
// once (several tabs, a script listing nodes) is answered by the rebuild that
// started after they arrived, whose rows were read while they were already
// waiting. A read is never answered by a rebuild that started before it
// arrived, so this coalescing cannot hide a write made before the read.
func (s *Store) FreshFleetNodes() ([]Node, error) {
	c := &s.fleetNodes
	arrived := c.rebuilds.Load()
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now().UTC()
	if c.now != nil {
		now = c.now()
	}
	if c.ok && c.rebuilds.Load() > arrived {
		return cloneNodes(c.rows), nil
	}
	if err := s.rebuildFleetNodes(now); err != nil {
		return nil, err
	}
	return cloneNodes(c.rows), nil
}

// FreshFleetNodesForTenant returns the fleet snapshot restricted to nodes for
// which tenantID has a current read grant. Missing tenant context is rejected.
func (s *Store) FreshFleetNodesForTenant(tenantID uint) ([]Node, error) {
	return s.FreshFleetNodesForTenantAction(tenantID, GrantActionRead)
}

// FreshFleetNodesForTenantAction returns the fresh fleet snapshot restricted
// to nodes for which tenantID has the requested current grant action. Read
// projections use GrantActionRead; scheduling and placement must use
// GrantActionUse so a read-only inventory grant cannot authorize execution.
func (s *Store) FreshFleetNodesForTenantAction(tenantID uint, action string) ([]Node, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	nodes, err := s.FreshFleetNodes()
	return s.filterFleetNodesForTenantAction(nodes, tenantID, action, err)
}

// FleetNodesForTenant returns the cached fleet snapshot restricted to nodes
// granted to tenantID. It is for read-only projections such as dashboards and
// inventories; explicit list/facet reads and scheduling decisions use the
// Fresh variant above.
func (s *Store) FleetNodesForTenant(tenantID uint) ([]Node, error) {
	return s.FleetNodesForTenantAction(tenantID, GrantActionRead)
}

// FleetNodesForTenantAction is the cached counterpart of
// FreshFleetNodesForTenantAction. It is intended for controller paths that
// already run on the fleet snapshot and still need an explicit grant action.
func (s *Store) FleetNodesForTenantAction(tenantID uint, action string) ([]Node, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	nodes, err := s.FleetNodes()
	return s.filterFleetNodesForTenantAction(nodes, tenantID, action, err)
}

func (s *Store) filterFleetNodesForTenant(nodes []Node, tenantID uint, err error) ([]Node, error) {
	return s.filterFleetNodesForTenantAction(nodes, tenantID, GrantActionRead, err)
}

func (s *Store) filterFleetNodesForTenantAction(nodes []Node, tenantID uint, action string, err error) ([]Node, error) {
	if err != nil || len(nodes) == 0 {
		return nodes, err
	}
	ids, err := s.resourceIDsForTenantAction(tenantID, ResourceTypeNode, action)
	if err != nil {
		return nil, err
	}
	allowed := make(map[uint]bool, len(ids))
	for _, id := range ids {
		allowed[id] = true
	}
	out := make([]Node, 0, len(nodes))
	for _, node := range nodes {
		if allowed[node.ID] {
			out = append(out, node)
		}
	}
	if err := s.applyTenantGPUGrants(out, tenantID, action); err != nil {
		return nil, err
	}
	return out, nil
}

// NodesByUUIDForTenant is the grant-filtered form of NodesByUUID used by
// placement requests that pin a deployment to explicit nodes.
func (s *Store) NodesByUUIDForTenant(uuids []string, tenantID uint) ([]Node, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	nodes, err := s.NodesByUUID(uuids)
	if err != nil || len(nodes) == 0 {
		return nodes, err
	}
	ids := make([]uint, 0, len(nodes))
	for _, node := range nodes {
		ids = append(ids, node.ID)
	}
	var grants []TenantResourceGrant
	now := time.Now().UTC()
	if err := s.reader().Where("tenant_id = ? AND resource_type = ? AND resource_id IN ? AND status = ? AND valid_from <= ? AND (valid_until IS NULL OR valid_until > ?)", tenantID, ResourceTypeNode, ids, GrantStatusActive, now, now).Find(&grants).Error; err != nil {
		return nil, err
	}
	allowed := make(map[uint]bool, len(grants))
	for _, grant := range grants {
		if grantAllowsAction(grant.Actions, GrantActionUse) {
			allowed[grant.ResourceID] = true
		}
	}
	out := make([]Node, 0, len(nodes))
	for _, node := range nodes {
		if allowed[node.ID] {
			out = append(out, node)
		}
	}
	if err := s.applyTenantGPUGrants(out, tenantID, GrantActionUse); err != nil {
		return nil, err
	}
	return out, nil
}

// CountNodesForTenant counts nodes a tenant may use without loading the fleet
// snapshot. It is used for pinned scheduling diagnostics, where the selected
// nodes are read narrowly but the refusal still reports how many authorized
// nodes were outside that narrow set.
func (s *Store) CountNodesForTenant(tenantID uint) (int, error) {
	if tenantID == 0 {
		return 0, ErrTenantContextRequired
	}
	ids, err := s.resourceIDsForTenantAction(tenantID, ResourceTypeNode, GrantActionUse)
	if err != nil {
		return 0, err
	}
	return len(ids), nil
}

// rebuildFleetNodes reads the fleet into the snapshot; the caller holds the
// lock. The counts are read before the rows: a change that lands while the
// rows are read makes the next read rebuild again. A failed read drops the
// snapshot, so the next read tries again instead of answering from rows
// older than what this rebuild was for.
func (s *Store) rebuildFleetNodes(now time.Time) error {
	c := &s.fleetNodes
	c.rebuilds.Add(1)
	changes, reports, names := c.changes.Load(), c.reports.Load(), c.displayNames.Load()
	rows, err := s.ListNodes()
	if err != nil {
		c.rows, c.ok = nil, false
		return err
	}
	c.rows, c.ok, c.started, c.changesAt, c.reportsAt, c.displayNamesAt = rows, true, now, changes, reports, names
	return nil
}

// fresh reports whether the snapshot may answer a read arriving at now.
func (c *fleetNodeCache) fresh(now time.Time) bool {
	if !c.ok {
		return false
	}
	age := now.Sub(c.started)
	if age >= fleetNodesMaxAge || c.changes.Load() != c.changesAt {
		return false
	}
	return c.reports.Load() == c.reportsAt || age < fleetNodesReportWindow
}

// RefreshFleetNodes rebuilds the snapshot now if a node report or change has
// landed since it was built, inside the report window too: the controller
// calls it once per batch of status reports, so the deployments the batch
// enqueues plan on those reports. Off, it does nothing.
func (s *Store) RefreshFleetNodes() error {
	c := &s.fleetNodes
	if !c.enabled.Load() {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ok && c.changes.Load() == c.changesAt && c.reports.Load() == c.reportsAt {
		return nil
	}
	return s.rebuildFleetNodes(c.now())
}

// FleetFactsGeneration counts explicit changes and reports that changed the facts
// used for placement or display, excluding ordinary measurement-only reports.
func (s *Store) FleetFactsGeneration() uint64 {
	return s.fleetNodes.changes.Load() + s.fleetNodes.displayNames.Load()
}

// FleetViewGeneration is a conservative stamp for a regular FleetNodes read
// about to start. Its cached rows may still have an earlier display hostname.
func (s *Store) FleetViewGeneration() uint64 {
	c := &s.fleetNodes
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.enabled.Load() || !c.ok {
		return s.FleetFactsGeneration()
	}
	return c.changes.Load() + c.displayNamesAt
}

// noteNodeChange counts a node change for FleetNodes: a routine status report
// waits for the report window, anything else is seen by the next read. A
// status report that changed what placement decides on also counts as a
// change (UpdateNodeStatus, nodePlacementFacts).
func (s *Store) noteNodeChange(reason string) {
	if reason == NodeChangeStatus {
		s.fleetNodes.reports.Add(1)
		return
	}
	s.fleetNodes.changes.Add(1)
}

// cloneNodes copies rows and each node's cards, so a caller's changes stay
// its own. Pointer fields (timestamps) are shared and never written through.
func cloneNodes(rows []Node) []Node {
	out := slices.Clone(rows)
	for i := range out {
		out[i].GPUs = slices.Clone(out[i].GPUs)
	}
	return out
}
