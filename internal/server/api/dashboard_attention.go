package api

import (
	"sync"
	"time"

	"aiseed.ai/aiseed/internal/server/api/dto"
)

// dashboardCache keeps the last tenant snapshot. Identity-specific tasks
// and token deadlines are deliberately outside it. Events mark generations;
// they do no work. A 2s floor bounds churn and 10s TTL bounds stale facts,
// including observations whose publisher has no structural event.
type dashboardCache struct {
	tenantID   uint
	revision   grantRevision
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
