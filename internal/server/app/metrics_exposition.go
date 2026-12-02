package app

import (
	"bytes"
	"net/http"
	"time"

	"aiseed.ai/aiseed/internal/server/proxy"
	"aiseed.ai/aiseed/internal/server/tsdb"
	"aiseed.ai/aiseed/internal/server/uxstore"
)

// gatewayMetrics serves /metrics: the gateway's own counters plus the request
// store's ingest counters, rendered in the Prometheus text exposition format
// (proxy.WritePrometheus).
//
// The request store's counters belong here because they are the only signal
// that the request log is losing records: a full queue drops a record and
// keeps counting, and without a counter a scrape or an alert there is nothing
// to notice it by - the request count it lowers looks like quiet traffic.
//
// The body is rendered into a buffer first so a rendering failure can still
// answer 500 with the headers not yet written; the whole body is a few tens of
// kilobytes (one family per deployment, and only for deployments that have
// seen traffic since the process started).
//
// The metrics forwarder's counters (ADR 0084) join the request store's for
// the same reason: a full or stalled forwarder only lowers the remote copy's
// freshness, which nothing else would notice.
//
// The shadow read form's counters (ADR 0085) join them: a diverging mirror
// is only visible in compared/diverged, and only while the shadow form runs.
func gatewayMetrics(px *proxy.Proxy, ux *uxstore.Store, forward *metricsForwardService, form *metricsReadForm) http.HandlerFunc {
	ingest := uxIngestSamples(ux)
	var mirrored func() []tsdb.Sample
	if forward != nil {
		mirrored = forward.forwarder.Samples()
	}
	var shadowSamples func() []tsdb.Sample
	if form != nil && form.shadow != nil {
		shadowSamples = shadowCounters(form.shadow)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		if err := px.WritePrometheus(&buf, ingest, mirrored, shadowSamples); err != nil {
			http.Error(w, "metrics unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(buf.Bytes())
	}
}

// shadowCounters renders the shadow sampler's counters (ADR 0085):
// compared rounds, diverging answers, and mirror errors. diverged/compared
// is the form's acceptance metric — under 1% is the vm-form gate.
func shadowCounters(s *shadowCompare) func() []tsdb.Sample {
	return func() []tsdb.Sample {
		compared, diverged, errored := s.counts()
		tms := time.Now().UnixMilli()
		labels := map[string]string{"node": "server"}
		value := func(metric string, v uint64) tsdb.Sample {
			return tsdb.Sample{Metric: "aiseed_metrics_shadow_" + metric, Labels: labels, Value: float64(v), TimeMS: tms}
		}
		return []tsdb.Sample{
			value("compared_total", compared),
			value("diverged_total", diverged),
			value("mirror_errors_total", errored),
		}
	}
}

// uxIngestSamples exposes the request store's counters as cumulative series.
// Observed is every record handed to the store, Dropped the ones lost to a
// full queue or a closed store, so dropped/observed is the loss rate; a
// non-zero FlushErrors is worse than either, because it counts whole write
// transactions whose data is gone.
func uxIngestSamples(ux *uxstore.Store) func() []tsdb.Sample {
	if ux == nil {
		return nil
	}
	return func() []tsdb.Sample {
		stats := ux.Stats()
		tms := time.Now().UnixMilli()
		labels := map[string]string{"node": "server"}
		value := func(metric string, v uint64) tsdb.Sample {
			return tsdb.Sample{Metric: "aiseed_ux_" + metric, Labels: labels, Value: float64(v), TimeMS: tms}
		}
		return []tsdb.Sample{
			value("requests_observed_total", stats.Observed),
			value("requests_dropped_total", stats.Dropped),
			value("rows_written_total", stats.RowsWritten),
			value("rows_sampled_away_total", stats.SampledAway),
			value("flush_errors_total", stats.FlushErrors),
			value("retain_errors_total", stats.RetainErrors),
		}
	}
}
