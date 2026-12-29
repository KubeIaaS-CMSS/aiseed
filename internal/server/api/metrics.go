package api

import (
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/store"
)

// metricsQuery serves range queries for the dashboards.
// GET /api/v1/metrics/query?metric=aiseed_gpu_utilization&range=24h&step=60s&node=..&gpu=..
// Optional start/end (unix ms) select an arbitrary window and take precedence
// over range; a missing end defaults to now, a missing start to end-range.
func (a *apiHandlers) metricsQuery(w http.ResponseWriter, r *http.Request) {
	tenantID := requestTenantID(r.Context())
	if tenantID == 0 {
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "tenant context required", nil)
		return
	}
	if a.d.MetricsQuery == nil {
		writeJSON(w, http.StatusOK, dto.NewList[dto.MonitorSeries](nil))
		return
	}
	q := r.URL.Query()
	metric := q.Get("metric")
	if metric == "" {
		writeProductError(w, http.StatusBadRequest, ErrorMetricRequired, "metric required", nil)
		return
	}
	rng := parseDur(q.Get("range"), 6*time.Hour)
	step := parseDur(q.Get("step"), time.Minute)
	end := time.Now().UTC()
	if v, err := strconv.ParseInt(q.Get("end"), 10, 64); err == nil && v > 0 {
		end = time.UnixMilli(v).UTC()
	}
	// A missing start looks back one `range` from the resolved end, so an
	// end-only request is a historical window, not a now-anchored one.
	start := end.Add(-rng)
	if v, err := strconv.ParseInt(q.Get("start"), 10, 64); err == nil && v > 0 {
		start = time.UnixMilli(v).UTC()
	}
	if q.Get("start") != "" || q.Get("end") != "" {
		if !start.Before(end) {
			writeProductError(w, http.StatusBadRequest, ErrorQueryWindowInvalid, "start must be before end", nil)
			return
		}
	}

	matchers := map[string]string{}
	for _, key := range []string{"node", "gpu", "gpu_uuid", "instance", "benchmark", "point", "iface", "hca", "role"} {
		if v := q.Get(key); v != "" {
			matchers[key] = v
		}
	}
	res, err := a.d.MetricsQuery(metric, matchers, start.UnixMilli(), end.UnixMilli(), step.Milliseconds())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	res, err = a.filterMetricSeriesForTenant(res, tenantID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// No data under a name the catalog does not define is a misspelt metric,
	// not an empty window: say so, with the names it is closest to. Data
	// under any name is answered, catalogued or not.
	if len(res) == 0 && a.d.Monitor != nil {
		if similar, known := similarMetrics(a.d.Monitor.Metrics(), metric); !known {
			writeProductError(w, http.StatusBadRequest, ErrorMetricUnknown, "unknown metric "+metric+"; similar: "+strings.Join(similar, ", "),
				map[string]any{"metric": metric, "similar": strings.Join(similar, ", ")})
			return
		}
	}
	writeJSON(w, http.StatusOK, dto.NewList(res))
}

// filterMetricSeriesForTenant applies the tenant boundary after the metrics
// backend query. VictoriaMetrics is a shared platform observation store and
// its callback predates tenant context, so a tenant request must prove every
// returned series through a deployment, instance, node grant, or an explicit
// tenant label before it reaches the wire. Unattributed series are platform
// diagnostics and are not exposed from a tenant-scoped request.
func (a *apiHandlers) filterMetricSeriesForTenant(series []dto.MonitorSeries, tenantID uint) ([]dto.MonitorSeries, error) {
	if tenantID == 0 {
		return nil, store.ErrTenantContextRequired
	}
	if len(series) == 0 {
		return nil, nil
	}
	if a.d.Store == nil {
		return nil, store.ErrTenantContextRequired
	}
	nodes, instances := map[string]bool{}, map[string]bool{}
	deps, runs := map[uint]bool{}, map[uint]bool{}
	for _, row := range series {
		l := row.Labels
		if n := l["node"]; n != "" && n != "server" {
			nodes[n] = true
		}
		if i := l["instance"]; i != "" {
			instances[i] = true
		}
		if id := parseUint(l["deployment"]); id != 0 {
			deps[id] = true
		}
		if id := parseUint(l["benchmark"]); id != 0 {
			runs[id] = true
		}
	}
	visibleNodes, err := a.d.Store.MetricNodesForTenant(tenantID, slices.Collect(maps.Keys(nodes)))
	if err != nil {
		return nil, err
	}
	visibleDeps, err := a.d.Store.DeploymentNamesForTenant(slices.Collect(maps.Keys(deps)), tenantID)
	if err != nil {
		return nil, err
	}
	visibleRuns, err := a.d.Store.MetricBenchmarksForTenant(tenantID, slices.Collect(maps.Keys(runs)))
	if err != nil {
		return nil, err
	}
	if len(instances) > 0 {
		matches, err := a.d.Store.InstanceUUIDsMatchingForTenant(tenantID, "", slices.Collect(maps.Keys(instances)), len(instances))
		if err != nil {
			return nil, err
		}
		clear(instances)
		for _, uuid := range matches {
			instances[uuid] = true
		}
	}
	out := make([]dto.MonitorSeries, 0, len(series))
	names := make(map[string]store.NodeName, len(visibleNodes))
	for uuid, node := range visibleNodes {
		names[uuid] = store.NodeName{Name: node.DisplayName()}
	}
	for _, row := range series {
		l := row.Labels
		if raw := l["tenant_id"]; raw != "" && raw != strconv.FormatUint(uint64(tenantID), 10) {
			continue
		}
		if raw := l["instance"]; raw != "" && !instances[raw] {
			continue
		}
		if raw := l["deployment"]; raw != "" {
			if _, ok := visibleDeps[parseUint(raw)]; !ok {
				continue
			}
		}
		if raw := l["benchmark"]; raw != "" && !visibleRuns[parseUint(raw)] {
			continue
		}
		node := l["node"]
		// Proxy and benchmark samples can come from the control plane instead
		// of a physical node. The deployment or run was checked above.
		syntheticServer := node == "server" && (l["deployment"] != "" || l["benchmark"] != "")
		if node != "" && !syntheticServer {
			if _, ok := visibleNodes[node]; !ok {
				continue
			}
		}
		if !metricCardVisible(visibleNodes[node].GPUs, l["gpu"], l["gpu_uuid"]) {
			continue
		}
		if l["tenant_id"] == "" && l["instance"] == "" && l["deployment"] == "" && l["benchmark"] == "" && node == "" {
			continue
		}
		out = append(out, row)
	}
	applySeriesNames(out, names, visibleDeps)
	return out, nil
}

func metricCardVisible(cards []store.GPU, index, uuid string) bool {
	if index == "" && uuid == "" {
		return true
	}
	for _, g := range cards {
		if (index == "" || strconv.Itoa(g.Index) == index) && (uuid == "" || uuid == g.UUID) {
			return true
		}
	}
	return false
}

// applySeriesNames copies labels before enriching a potentially cached response.
func applySeriesNames(series []dto.MonitorSeries, nodes map[string]store.NodeName, deps map[uint]store.DeploymentName) {
	if len(nodes) == 0 && len(deps) == 0 {
		return
	}
	for i := range series {
		node, nodeOK := nodes[series[i].Labels["node"]]
		dep, depOK := deps[parseUint(series[i].Labels["deployment"])]
		nodeOK = nodeOK && node.Name != ""
		depOK = depOK && dep.Name != ""
		if !nodeOK && !depOK {
			continue
		}
		labels := make(map[string]string, len(series[i].Labels)+4)
		for key, value := range series[i].Labels {
			labels[key] = value
		}
		if nodeOK {
			labels["node_name"] = node.Name
			if node.Deleted {
				labels["node_deleted"] = "true"
			}
		}
		if depOK {
			labels["deployment_name"] = dep.Name
			if dep.Deleted {
				labels["deployment_deleted"] = "true"
			}
		}
		series[i].Labels = labels
	}
}

func parseDur(s string, def time.Duration) time.Duration {
	if s == "" {
		return def
	}
	if d, err := time.ParseDuration(s); err == nil {
		return d
	}
	return def
}

// similarMetrics reports whether metric is a catalogued series and, when it
// is not, up to five catalogued names closest to it: most "_"-separated
// words in common, then fewest words besides, then longest shared prefix.
func similarMetrics(catalog []dto.MonitorMetricSeries, metric string) (similar []string, known bool) {
	words := map[string]bool{}
	for _, w := range strings.Split(strings.TrimPrefix(metric, "aiseed_"), "_") {
		if w != "" {
			words[w] = true
		}
	}
	type scored struct {
		name                  string
		common, extra, shared int
	}
	var ranked []scored
	for _, c := range catalog {
		if c.Series == metric {
			return nil, true
		}
		common, extra := 0, 0
		for _, w := range strings.Split(strings.TrimPrefix(c.Series, "aiseed_"), "_") {
			if words[w] {
				common++
			} else {
				extra++
			}
		}
		if common == 0 {
			continue
		}
		shared := 0
		for shared < len(c.Series) && shared < len(metric) && c.Series[shared] == metric[shared] {
			shared++
		}
		ranked = append(ranked, scored{c.Series, common, extra, shared})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].common != ranked[j].common {
			return ranked[i].common > ranked[j].common
		}
		if ranked[i].extra != ranked[j].extra {
			return ranked[i].extra < ranked[j].extra
		}
		if ranked[i].shared != ranked[j].shared {
			return ranked[i].shared > ranked[j].shared
		}
		return ranked[i].name < ranked[j].name
	})
	for i := 0; i < len(ranked) && i < 5; i++ {
		similar = append(similar, ranked[i].name)
	}
	return similar, false
}
