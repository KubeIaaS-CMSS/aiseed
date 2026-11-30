package api

import (
	"errors"
	"net/http"
)

// errMetricsUnavailable is all a scraper learns from a server whose assembly
// wired no exposition. It names no dependency, path or configuration.
var errMetricsUnavailable = errors.New("metrics unavailable")

// metricsExposition is the handler /metrics is registered with.
//
// The route is registered unconditionally: the route inventory and the
// platform limit's allowlist both name routes by pattern, so a route that
// exists only when an assembly wired something would make those two disagree
// with what this server actually serves. An assembly that wired no exposition
// answers a fixed 503 - the same "unavailable" answer a scraper gets from any
// other unconfigured endpoint, with no detail about why.
func (d Deps) metricsExposition() http.HandlerFunc {
	if d.GatewayStatus.Metrics != nil {
		return d.GatewayStatus.Metrics
	}
	return func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusServiceUnavailable, errMetricsUnavailable)
	}
}
