package api

import (
	"sync"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/deployment"
)

// dashboardCache owns the public derived snapshot. Identity-specific tasks
// and token deadlines are deliberately outside it. Events mark generations;
// they do no work. A 2s floor bounds churn and 10s TTL bounds stale facts,
// including observations whose publisher has no structural event.
type dashboardCache struct {
	mu         sync.Mutex
	at         time.Time
	generation uint64
	value      *dto.DashboardSummary
}

func (a *apiHandlers) dashboardGeneration() uint64 {
	if a.d.Bus == nil {
		return 0
	}
	var out uint64
	for _, topic := range []string{"node", "instance", "deployment", "model", "modelfile", "storage", "provider", "setting"} {
		out += a.d.Bus.Generation(topic)
	}
	return out
}
func attentionGroup(key, href string, count *int) dto.DashboardAttentionGroup {
	if count == nil || *count == 0 {
		href = ""
	}
	return dto.DashboardAttentionGroup{Key: key, Href: href, Count: count}
}
func countPointer(n int) *int { return &n }
func completeAttention(groups []dto.DashboardAttentionGroup) dto.DashboardAttention {
	out := dto.DashboardAttention{Groups: groups}
	for _, group := range groups {
		if group.Count != nil {
			out.Total += *group.Count
			if *group.Count > 0 {
				out.ActiveGroups++
			}
		}
	}
	return out
}
func storageProblemCount(storage dto.Storage) int {
	n := 0
	for _, node := range storage.Nodes.Problems {
		if node.State != "offline" {
			n++
		}
	}
	return n
}
func storageHasProblems(storage dto.Storage) bool { return storageProblemCount(storage) > 0 }
func failedService(service dto.MonitorServiceRow) bool {
	if service.State != "running" {
		return false
	}
	switch service.Health.Status {
	case "failed", "timeout", "no_replica":
		return true
	}
	return false
}
func (a *apiHandlers) dashboardModels() (*dto.DashboardModels, error) {
	ids, err := a.d.Store.ModelIDs()
	if err != nil {
		return nil, err
	}
	files, storages, nodes, err := a.d.Store.ModelPresenceFacts(ids)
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
func (a *apiHandlers) dashboardStorage() (*dto.DashboardStorage, int, error) {
	facts, err := a.d.Store.StorageStatusFacts()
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
