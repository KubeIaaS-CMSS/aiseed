package proxy

import (
	"sync/atomic"
	"time"

	"aiseed.ai/aiseed/internal/server/tsdb"
)

// The gateway's operational series: whether it can route at all, how much
// entrance pressure it carries, and what keeping request bodies costs. They
// are not inference metrics - they are not per deployment, they are not in
// inferencemetrics.GatewayDefinitions, and no per-deployment chart reads them.
// They exist for /metrics: the numbers an operator needs before the gateway
// stops answering, which the per-request series only show afterwards.
const (
	// routingLoaded is 1 once the routing table holds a snapshot. At 0 every
	// /v1 request is refused, so this is the gateway's liveness in one series
	// (/readyz?function=gateway asks the same question over HTTP).
	metricRoutingLoaded = "aiseed_proxy_routing_loaded"
	// routeDeployments and routeTargets size the snapshot: deployments it
	// knows and instances it can send a request to. A drop to zero targets is
	// "no model can be served", which per-deployment series hide: the
	// deployment that lost its last instance simply stops reporting.
	metricRouteDeployments = "aiseed_proxy_route_deployments"
	metricRouteTargets     = "aiseed_proxy_route_targets"
	// inflightRequests counts the requests the gateway is forwarding right
	// now, across deployments: the entrance's own load, which no single
	// per-deployment series shows.
	metricInflightRequests = "aiseed_proxy_inflight_requests"
	// wakeHeldRequests and wakeHeldLimit are the requests held for a sleeping
	// deployment and the bound on them (wakeHoldTotal). Their ratio is the
	// entrance's saturation: at the limit, requests are refused rather than
	// held.
	metricWakeHeldRequests = "aiseed_proxy_wake_held_requests"
	metricWakeHeldLimit    = "aiseed_proxy_wake_held_limit"
	// bodySpooled counts request bodies that left memory for a temporary file
	// (a body is read more than once: model extraction, rewriting, replay),
	// by the reason they did: "threshold" (larger than the memory threshold)
	// or "budget" (the in-memory budget was full). A steady stream means the
	// request path is doing disk I/O.
	metricBodySpooled      = "aiseed_proxy_body_spooled_total"
	metricBodySpooledBytes = "aiseed_proxy_body_spooled_bytes_total"
	// bodySpoolErrors counts spool attempts a full disk or a permissions
	// problem refused: each one fails the request that needed it.
	metricBodySpoolErrors = "aiseed_proxy_body_spool_errors_total"
	// bodyMemoryBytes and bodyMemoryBudgetBytes are the bytes currently
	// buffered in memory and the cap. At the cap, bodies spill to disk.
	metricBodyMemoryBytes       = "aiseed_proxy_body_memory_bytes"
	metricBodyMemoryBudgetBytes = "aiseed_proxy_body_memory_budget_bytes"
)

// spool reasons, as the label of metricBodySpooled.
const (
	spoolThreshold = "threshold"
	spoolBudget    = "budget"
)

// spooled are the process-wide body spool counters. They are package level
// because the spool itself is: replayBody is created from request handlers
// with no accountant or proxy in hand, and a body that spills costs the same
// whichever handler asked for it.
var spooled struct {
	threshold     atomic.Uint64
	budget        atomic.Uint64
	thresholdByte atomic.Uint64
	budgetByte    atomic.Uint64
	errors        atomic.Uint64
}

// noteSpooled records a body that went to a temporary file.
func noteSpooled(reason string, bytes int64) {
	count, byteCount := &spooled.threshold, &spooled.thresholdByte
	if reason == spoolBudget {
		count, byteCount = &spooled.budget, &spooled.budgetByte
	}
	count.Add(1)
	byteCount.Add(uint64(max(bytes, 0)))
}

// noteSpoolError records a spool attempt that failed.
func noteSpoolError() { spooled.errors.Add(1) }

// operationalSamples renders the gateway's operational series as of now. It
// reads atomics and two locked counters, and like the accounting samples it
// leaves every flush state untouched.
func (p *Proxy) operationalSamples() []tsdb.Sample {
	if p == nil {
		return nil
	}
	tms := time.Now().UnixMilli()
	deployments, targets := 0, 0
	if p.routes != nil {
		if snap := p.routes.current.Load(); snap != nil {
			deployments = len(snap.byName)
			for _, routes := range snap.byName {
				for _, route := range routes {
					targets += len(route.candidates)
				}
			}
		}
	}
	loaded := 0.0
	if p.RoutingReady() {
		loaded = 1
	}
	held := 0
	if p.hold != nil {
		held = p.hold.totalHeld()
	}
	samples := make([]tsdb.Sample, 0, 12)
	samples = append(samples,
		tsdb.Sample{Metric: metricRoutingLoaded, Labels: serverLabels(), Value: loaded, TimeMS: tms},
		tsdb.Sample{Metric: metricRouteDeployments, Labels: serverLabels(), Value: float64(deployments), TimeMS: tms},
		tsdb.Sample{Metric: metricRouteTargets, Labels: serverLabels(), Value: float64(targets), TimeMS: tms},
		tsdb.Sample{Metric: metricInflightRequests, Labels: serverLabels(), Value: float64(p.live.count()), TimeMS: tms},
		tsdb.Sample{Metric: metricWakeHeldRequests, Labels: serverLabels(), Value: float64(held), TimeMS: tms},
		tsdb.Sample{Metric: metricWakeHeldLimit, Labels: serverLabels(), Value: float64(wakeHoldTotal), TimeMS: tms},
		tsdb.Sample{Metric: metricBodyMemoryBytes, Labels: serverLabels(), Value: float64(replayBudget.Load()), TimeMS: tms},
		tsdb.Sample{Metric: metricBodyMemoryBudgetBytes, Labels: serverLabels(), Value: float64(bodyMemoryBudget), TimeMS: tms},
		tsdb.Sample{Metric: metricBodySpoolErrors, Labels: serverLabels(), Value: float64(spooled.errors.Load()), TimeMS: tms},
	)
	for _, reason := range []string{spoolThreshold, spoolBudget} {
		count, byteCount := &spooled.threshold, &spooled.thresholdByte
		if reason == spoolBudget {
			count, byteCount = &spooled.budget, &spooled.budgetByte
		}
		labels := map[string]string{"node": serverNodeLabel, "reason": reason}
		samples = append(samples,
			tsdb.Sample{Metric: metricBodySpooled, Labels: labels, Value: float64(count.Load()), TimeMS: tms},
			tsdb.Sample{Metric: metricBodySpooledBytes, Labels: labels, Value: float64(byteCount.Load()), TimeMS: tms},
		)
	}
	return samples
}

// serverLabels is the label set of a series that belongs to the server process
// rather than to one deployment.
func serverLabels() map[string]string { return map[string]string{"node": serverNodeLabel} }
