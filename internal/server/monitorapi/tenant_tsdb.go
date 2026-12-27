package monitorapi

import (
	"context"
	"strconv"

	"aiseed.ai/aiseed/internal/server/monitor"
	"aiseed.ai/aiseed/internal/server/tsdb"
)

// tenantTSDB is a read-side projection over the shared metrics store. Metrics
// are historically labelled by deployment, instance or node rather than by
// tenant, so the projection filters returned series against the already
// tenant-scoped monitor inventory. Unattributed series are intentionally
// hidden for a tenant; exposing them would turn an old unlabeled sample into
// a cross-tenant aggregate.
type tenantTSDB struct {
	inner  tsdb.Store
	tenant string
	cards  map[string][]monitor.GPURef
	deps   map[string]struct{}
	inst   map[string]struct{}
	nodes  map[string]struct{}
}

func scopedTSDB(inner tsdb.Store, inv monitor.Inventory, tenantID uint) tsdb.Store {
	if inner == nil || tenantID == 0 {
		return inner
	}
	t := &tenantTSDB{inner: inner, tenant: itoa(tenantID), cards: map[string][]monitor.GPURef{}, deps: map[string]struct{}{}, inst: map[string]struct{}{}, nodes: map[string]struct{}{}}
	for _, g := range inv.GPUs {
		t.cards[g.NodeUUID] = append(t.cards[g.NodeUUID], g)
	}
	for _, d := range inv.Deployments {
		t.deps[itoa(d.ID)] = struct{}{}
	}
	for _, i := range inv.Instances {
		t.inst[i.UUID] = struct{}{}
	}
	for _, n := range inv.Nodes {
		t.nodes[n.UUID] = struct{}{}
	}
	return t
}

func (t *tenantTSDB) WriteBatch(samples []tsdb.Sample) error { return t.inner.WriteBatch(samples) }
func (t *tenantTSDB) Retain(ctx context.Context, olderThanMS int64) error {
	return t.inner.Retain(ctx, olderThanMS)
}
func (t *tenantTSDB) Close() error { return t.inner.Close() }

func (t *tenantTSDB) QueryRange(metric string, matchers map[string]string, startMS, endMS, stepMS int64) ([]tsdb.Series, error) {
	if !t.matchersAllowed(matchers) {
		return []tsdb.Series{}, nil
	}
	rows, err := t.inner.QueryRange(metric, matchers, startMS, endMS, stepMS)
	if err != nil {
		return nil, err
	}
	out := make([]tsdb.Series, 0, len(rows))
	for _, row := range rows {
		if t.allowed(row.Labels) {
			out = append(out, row)
		}
	}
	return out, nil
}

func (t *tenantTSDB) QueryLatest(metric string, matchers map[string]string, sinceMS int64, asOfMS ...int64) ([]tsdb.LatestPoint, error) {
	if !t.matchersAllowed(matchers) {
		return []tsdb.LatestPoint{}, nil
	}
	rows, err := t.inner.QueryLatest(metric, matchers, sinceMS, asOfMS...)
	if err != nil {
		return nil, err
	}
	out := make([]tsdb.LatestPoint, 0, len(rows))
	for _, row := range rows {
		if t.allowed(row.Labels) {
			out = append(out, row)
		}
	}
	return out, nil
}

func (t *tenantTSDB) matchersAllowed(matchers map[string]string) bool {
	// Server-origin samples (for example proxy accounting) carry the
	// synthetic node label "server". That label is not a tenant-owned node;
	// ownership is established by the deployment or instance label on the
	// same series. Keep rejecting an unattributed server series below.
	syntheticServer := matchers["node"] == "server" && (matchers["deployment"] != "" || matchers["instance"] != "")
	for key, value := range matchers {
		switch key {
		case "tenant_id":
			if value != t.tenant {
				return false
			}
		case "benchmark":
			// A shared node does not establish ownership of a benchmark. Only
			// the benchmark-aware metrics API has access to the run inventory.
			return false
		case "deployment":
			if _, ok := t.deps[value]; !ok {
				return false
			}
		case "instance":
			if _, ok := t.inst[value]; !ok {
				return false
			}
		case "node":
			if value == "server" && syntheticServer {
				continue
			}
			if _, ok := t.nodes[value]; !ok {
				return false
			}
		}
	}
	return true
}

func (t *tenantTSDB) allowed(labels map[string]string) bool {
	if !t.matchersAllowed(labels) {
		return false
	}
	node := labels["node"]
	if node == "" && labels["instance"] == "" && labels["deployment"] == "" {
		return false
	}
	if node == "server" && (labels["instance"] != "" || labels["deployment"] != "") {
		// "server" is the synthetic source label used by control-plane
		// metrics. The deployment/instance checks in matchersAllowed above
		// provide the tenant boundary for these samples.
		return true
	}
	index, uuid := labels["gpu"], labels["gpu_uuid"]
	if index == "" && uuid == "" {
		return true
	}
	for _, g := range t.cards[node] {
		if (index == "" || index == strconv.Itoa(g.Index)) && (uuid == "" || uuid == g.UUID) {
			return true
		}
	}
	return false
}

func itoa(id uint) string {
	if id == 0 {
		return "0"
	}
	const digits = "0123456789"
	var buf [20]byte
	i := len(buf)
	for id > 0 {
		i--
		buf[i] = digits[id%10]
		id /= 10
	}
	return string(buf[i:])
}
