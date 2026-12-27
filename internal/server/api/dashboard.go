package api

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/deployment"
	"aiseed.ai/aiseed/internal/server/store"
)

// dashboardSummary answers GET /dashboard/summary: the fleet counts and
// capacity groups the dashboard shows, so the page no longer fetches every
// node and deployment to count them. label_key picks the label the capacity
// is grouped by.
func (a *apiHandlers) dashboardSummary(w http.ResponseWriter, r *http.Request) {
	out, err := a.buildDashboard(r.Context(), strings.TrimSpace(r.URL.Query().Get("label_key")))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out.Tasks = a.dashboardTasks(r)
	out.ExpiringTokens, err = a.overviewExpiringTokens(r, time.Now().UTC())
	// Token failures do not turn an unknown count into zero or poison the
	// public fleet cache; every request retains its own identity and deadline.
	var tokenCount *int
	if _, authenticated := a.claimsFromRequest(r); err == nil && authenticated && tokenMetadataVisible(r) {
		tokenCount = countPointer(len(out.ExpiringTokens))
	}
	groups := append([]dto.DashboardAttentionGroup(nil), out.Attention.Groups...)
	groups[0] = attentionGroup("expiringTokens", "/apikeys?expiry=expiring", tokenCount)
	out.Attention = completeAttention(groups)
	writeJSON(w, http.StatusOK, out)
}

func (a *apiHandlers) buildDashboard(ctx context.Context, labelKey string) (dto.DashboardSummary, error) {
	nodes, err := a.d.Store.FleetNodesForTenant(requestTenantID(ctx))
	if err != nil {
		return dto.DashboardSummary{}, err
	}
	nodes = a.nodeConnectionViews(nodes)
	rows, deps, _, err := a.listRowsForContext(ctx)
	if err != nil {
		return dto.DashboardSummary{}, err
	}
	states := rows.States()
	out := summarizeNodes(nodes, labelKey)
	out.CurrentMetrics = a.dashboardCurrentMetrics(nodes)
	out.Cards = a.dashboardCards(ctx)
	out.Deployments.Total = len(deps)
	for i := range deps {
		d := &deps[i]
		if d.Sleepable {
			out.Deployments.Sleepable++
		}
		// A sleeping or asleep deployment serves nothing, so it is counted as
		// sleeping, not running; whatever no bucket names is Other.
		switch states[d.ID] {
		case "running":
			out.Deployments.Running++
		case "pulling", "starting":
			out.Deployments.Warming++
		case deployment.StateSleeping, deployment.StateAsleep:
			out.Deployments.Sleeping++
		case "pending":
			out.Deployments.Pending++
		default:
			out.Deployments.Other++
		}
	}
	facts, err := a.currentDashboardFacts(ctx, nodes)
	if err == nil {
		out.Attention, out.Models, out.Storage = facts.Attention, facts.Models, facts.Storage
	}
	return out, nil
}

func (a *apiHandlers) currentDashboardFacts(ctx context.Context, nodes []store.Node) (dto.DashboardSummary, error) {
	tenantID := requestTenantID(ctx)
	revision, err := a.d.Store.TenantGrantRevision(tenantID)
	if err != nil {
		return dto.DashboardSummary{}, err
	}
	c := &a.overview.dashboard
	c.mu.Lock()
	defer c.mu.Unlock()
	generation := a.dashboardGeneration()
	if c.value != nil && c.tenantID == tenantID && c.revision == revision {
		age := time.Since(c.at)
		if age < 10*time.Second && (generation == c.generation || age < 2*time.Second) {
			return *c.value, nil
		}
	}
	out, err := a.buildDashboardFacts(ctx, nodes)
	if err != nil {
		return out, err
	}
	c.tenantID, c.revision = tenantID, revision
	c.value = &out
	c.generation = generation
	c.at = time.Now().UTC()
	return out, nil
}
func (a *apiHandlers) buildDashboardFacts(ctx context.Context, nodes []store.Node) (dto.DashboardSummary, error) {
	var out dto.DashboardSummary
	out.Attention.Groups = []dto.DashboardAttentionGroup{attentionGroup("expiringTokens", "", nil)}
	offline := 0
	offlineQuery := listQuery{states: map[string]bool{"offline": true}}
	for _, node := range nodes {
		if offlineQuery.matchesState(node.ConnectionState()) {
			offline++
		}
	}
	out.Attention.Groups = append(out.Attention.Groups, attentionGroup("offlineNodes", "/nodes?state=offline", countPointer(offline)))
	var unusable *int
	if inventory, e := a.currentGPUInventoryForContext(ctx); e == nil {
		n := 0
		filter := gpuListFilter{allocation: map[string]bool{"unusable": true}}
		for i := range inventory.physical.Items {
			if filter.matches(&inventory.physical.Items[i]) {
				n++
			}
		}
		unusable = countPointer(n)
	}
	out.Attention.Groups = append(out.Attention.Groups, attentionGroup("unusableGPUs", "/gpus?allocation_state=unusable", unusable))
	var failed *int
	if a.d.Monitor != nil {
		if monitor, e := a.d.Monitor.Overview(ctx, 6*time.Hour); e == nil {
			n := 0
			for _, service := range monitor.Services {
				if failedService(service) {
					n++
				}
			}
			failed = countPointer(n)
		}
	}
	out.Attention.Groups = append(out.Attention.Groups, attentionGroup("failedServices", "/monitor?attention=failed", failed))
	var failedModels *int
	if models, e := a.dashboardModels(ctx); e == nil {
		out.Models = models
		failedModels = countPointer(models.Failed)
	}
	out.Attention.Groups = append(out.Attention.Groups, attentionGroup("failedModels", "/models?presence=failed", failedModels))
	var problemStorages *int
	if storage, n, e := a.dashboardStorage(ctx); e == nil {
		out.Storage = storage
		problemStorages = countPointer(n)
	}
	out.Attention.Groups = append(out.Attention.Groups, attentionGroup("problemStorages", "/storage?attention=problem", problemStorages))
	var public, private *int
	if providers, e := a.d.Store.ListProvidersForTenant(requestTenantID(ctx)); e == nil {
		public, private = countPointer(0), countPointer(0)
		for _, p := range providers {
			if providerMatches(p, map[string]bool{"invalid": true}, map[string]bool{"public_cloud": true}) {
				*public++
			}
			if providerMatches(p, map[string]bool{"invalid": true}, map[string]bool{"private_cloud": true}) {
				*private++
			}
		}
	}
	out.Attention.Groups = append(out.Attention.Groups, attentionGroup("invalidPublicClouds", "/providers?state=invalid&category=public_cloud", public), attentionGroup("invalidPrivateClouds", "/providers?state=invalid&category=private_cloud", private))
	out.Attention = completeAttention(out.Attention.Groups)
	return out, nil
}

// dashboardCards is the scheduling overview's fleet summary, read from its
// cache so a dashboard poll does not rebuild the overview; nil when it cannot
// be built, which the dashboard shows as unknown rather than as no cards.
func (a *apiHandlers) dashboardCards(ctx context.Context) *dto.DashboardCards {
	snap, err := a.currentOverviewForContext(ctx)
	if err != nil {
		if a.d.Log != nil {
			a.d.Log.Warn("dashboard card summary unavailable", "error", err)
		}
		return nil
	}
	return &dto.DashboardCards{OverviewSummary: snap.summary, Allocated: snap.summary.Awake + snap.summary.Asleep}
}

// dashboardTasks counts the batches the caller may see by status, and the
// evaluation runs in flight and queued, each in one count query rather than a
// list read.
func (a *apiHandlers) dashboardTasks(r *http.Request) dto.DashboardTasks {
	var out dto.DashboardTasks
	if counter, ok := a.d.Batches.(BatchCounter); ok {
		counts, err := counter.CountByStatus(a.batchCaller(r), []string{"validating", "in_progress", "finalizing"})
		if err == nil {
			out.Batches = &dto.DashboardBatches{Active: counts["in_progress"] + counts["finalizing"], Waiting: counts["validating"]}
		} else if a.d.Log != nil {
			a.d.Log.Warn("dashboard batch count unavailable", "error", err)
		}
	}
	if n, err := a.d.Store.CountActiveBenchmarkRuns(); err == nil {
		out.Benchmarks = int(n)
	} else if a.d.Log != nil {
		a.d.Log.Warn("dashboard benchmark count unavailable", "error", err)
	}
	if n, err := a.d.Store.CountQueuedBenchmarkRuns(); err == nil {
		out.BenchmarksQueued = int(n)
	} else if a.d.Log != nil {
		a.d.Log.Warn("dashboard queued benchmark count unavailable", "error", err)
	}
	return out
}

// BatchCounter is the count side of a BatchService: the batches the caller
// may see in each of the states, counted without reading them; a state with
// none is absent. The app's batch console implements it.
type BatchCounter interface {
	CountByStatus(c BatchCaller, states []string) (map[string]int, error)
}

// nodeCapacity is what one node adds to a capacity group.
type nodeCapacity struct {
	gpus, unusable int
	vramGiB        float64
}

// capacityOf sums what the fleet can actually run on. Cards owned
// elsewhere (passed through, or with no driver) are part of the node's
// hardware and are shown in its detail, but they are nobody's capacity and
// counting them as unhealthy would report a fleet-wide fault that is not
// there.
func capacityOf(n *store.Node) nodeCapacity {
	owned := n.OwnedGPUs()
	c := nodeCapacity{gpus: n.GPUCount}
	for i := range owned {
		c.vramGiB += float64(owned[i].MemoryTotal) / bytesPerGiB
		if !owned[i].CanTakeWork() {
			c.unusable++
		}
	}
	return c
}

// summarizeNodes counts the fleet and groups its capacity by vendor and by
// the label key asked for.
func summarizeNodes(nodes []store.Node, wantKey string) dto.DashboardSummary {
	out := dto.DashboardSummary{ByVendor: []dto.CapacityGroup{}, LabelKeys: []string{}, ByLabel: []dto.CapacityGroup{}}
	labels := make([]map[string]string, len(nodes))
	keyCounts := map[string]int{}
	byVendor := capacityGroups{}
	for i := range nodes {
		n := &nodes[i]
		switch n.ConnectionState() {
		case store.NodeStateOnline:
			out.Nodes.Online++
		case store.NodeStateOffline:
			out.Nodes.Offline++
		case store.NodeStateConnecting:
			out.Nodes.Connecting++
		}
		c := capacityOf(n)
		out.Nodes.GPUs += c.gpus
		out.Nodes.UnusableGPUs += c.unusable
		out.Nodes.VRAMGiB += c.vramGiB
		out.Nodes.MemoryGiB += float64(n.MemTotalKB) * 1024 / bytesPerGiB
		owned := n.OwnedGPUs()
		if len(owned) == 0 {
			vendor := nodeDTOGPUVendor(n)
			if vendor == "" {
				vendor = "unknown"
			}
			byVendor.add(dto.CapacityGroup{Key: vendor}, c)
		} else {
			vendorCapacity := map[string]nodeCapacity{}
			for _, gpu := range owned {
				vendor := gpu.Vendor
				if vendor == "" {
					vendor = nodeDTOGPUVendor(n)
				}
				if vendor == "" {
					vendor = "unknown"
				}
				card := vendorCapacity[vendor]
				card.gpus++
				card.vramGiB += float64(gpu.MemoryTotal) / bytesPerGiB
				if !gpu.CanTakeWork() {
					card.unusable++
				}
				vendorCapacity[vendor] = card
			}
			for vendor, card := range vendorCapacity {
				byVendor.add(dto.CapacityGroup{Key: vendor}, card)
			}
		}
		// A node whose labels cannot be read has none, as the DTO shows it.
		labels[i], _ = store.NodeLabels(n.Labels)
		for key := range labels[i] {
			keyCounts[key]++
		}
	}
	out.Nodes.Total = len(nodes)
	out.ByVendor = byVendor.sorted()
	for key := range keyCounts {
		out.LabelKeys = append(out.LabelKeys, key)
	}
	sort.Slice(out.LabelKeys, func(i, j int) bool {
		a, b := out.LabelKeys[i], out.LabelKeys[j]
		return keyCounts[a] > keyCounts[b] || keyCounts[a] == keyCounts[b] && a < b
	})
	// The picked key falls back to the most widely used one, also when a
	// label edit removed it from every node.
	if keyCounts[wantKey] > 0 {
		out.LabelKey = wantKey
	} else if len(out.LabelKeys) > 0 {
		out.LabelKey = out.LabelKeys[0]
	}
	if out.LabelKey != "" {
		byLabel := capacityGroups{}
		for i := range nodes {
			group := dto.CapacityGroup{Unlabeled: true}
			if value, ok := labels[i][out.LabelKey]; ok {
				group = dto.CapacityGroup{Key: out.LabelKey + "=" + value}
			}
			byLabel.add(group, capacityOf(&nodes[i]))
		}
		out.ByLabel = byLabel.sorted()
	}
	return out
}

// capacityGroups accumulates groups by key; the unlabeled group has its own
// slot so no label value can collide with it.
type capacityGroups map[string]*dto.CapacityGroup

func (g capacityGroups) add(group dto.CapacityGroup, c nodeCapacity) {
	slot := group.Key
	if group.Unlabeled {
		slot = "\x00unlabeled"
	}
	row := g[slot]
	if row == nil {
		row = &group
		g[slot] = row
	}
	row.Nodes++
	row.GPUs += c.gpus
	row.VRAMGiB += c.vramGiB
	row.UnusableGPUs += c.unusable
}

// sorted lists the groups most GPUs first, then by key.
func (g capacityGroups) sorted() []dto.CapacityGroup {
	out := make([]dto.CapacityGroup, 0, len(g))
	for _, row := range g {
		out = append(out, *row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].GPUs != out[j].GPUs {
			return out[i].GPUs > out[j].GPUs
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func (a *apiHandlers) dashboardModels(ctx context.Context) (*dto.DashboardModels, error) {
	tenantID := requestTenantID(ctx)
	ids, err := a.d.Store.ModelIDsForTenant(tenantID)
	if err != nil {
		return nil, err
	}
	files, storages, nodes, err := a.d.Store.ModelPresenceFactsForTenant(ids, tenantID)
	if err != nil {
		return nil, err
	}
	lookup := presenceLookup{PreparationReads: deployment.NewPreparationReads(a.d.Preparation), files: files, storages: storages, nodes: nodes}
	out := &dto.DashboardModels{Total: len(ids)}
	for _, id := range ids {
		var model dto.Model
		lookup.fill(&model, id)
		p := modelPresenceSummary(model)
		if p.ReadyNodes+p.ReadyStorages > 0 {
			out.Ready++
		}
		if p.InFlight > 0 {
			out.Preparing++
		}
		if modelHasFailedLocations(p) {
			out.Failed++
		}
	}
	return out, nil
}
func (a *apiHandlers) dashboardStorage(ctx context.Context) (*dto.DashboardStorage, int, error) {
	facts, err := a.d.Store.StorageStatusFactsForTenant(requestTenantID(ctx))
	if err != nil {
		return nil, 0, err
	}
	out := &dto.DashboardStorage{Rows: []dto.DashboardStorageRow{}}
	problems := 0
	for i := range facts.Storages {
		row := &facts.Storages[i]
		item := dto.Storage{Nodes: dto.StorageNodes{Problems: []dto.StorageNodeStatus{}}}
		a.fillStorageNodeStatuses(&item, row, facts.Nodes, facts.Targets[row.ID], facts.States[row.ID], true)
		problemCount := storageProblemCount(item)
		if storageHasProblems(item) {
			problems++
		}
		// Shared capacity is one filesystem, reported by any of its ready nodes.
		if !proto.StorageShared(row.Type) {
			continue
		}
		out.SharedCount++
		capacity := dto.DashboardStorageRow{ID: row.ID, Name: row.Name, Problems: problemCount}
		if row.TotalBytes > 0 {
			total, available := row.TotalBytes, row.AvailableBytes
			capacity.Total = &total
			capacity.Available = &available
		} else {
			for _, node := range item.Nodes.All {
				if node.TotalBytes > 0 {
					total, available := node.TotalBytes, node.AvailableBytes
					capacity.Total = &total
					capacity.Available = &available
					break
				}
			}
		}
		out.Rows = append(out.Rows, capacity)
	}
	return out, problems, nil
}
