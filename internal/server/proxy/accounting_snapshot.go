package proxy

import (
	"strconv"
	"time"

	"aiseed.ai/aiseed/internal/server/tsdb"
)

func (a *Accountant) snapshotAndClearDirty() ([]uint, []tsdb.Sample) {
	tms := a.clock().UnixMilli()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pruneRoutingSeriesLocked(time.UnixMilli(tms))
	var ids []uint
	var out []tsdb.Sample
	for id, c := range a.counters {
		if !c.dirty && c.inflight == 0 {
			continue
		}
		ids = append(ids, id)
		c.dirty = false
		out = append(out, a.counterSamplesLocked(id, c, tms)...)
	}
	return ids, out
}

// counterSamplesLocked renders one deployment's cumulative counters as tsdb
// samples. It reads state only: dirty is neither examined nor cleared and no
// routing series is pruned, so a caller that must not disturb the flush cycle
// (the /metrics exposition) can use it too.
//
// The caller holds a.mu, which the histograms rely on: a bucket slice grows in
// place, so rendering outside the lock would race with a concurrent Finish.
func (a *Accountant) counterSamplesLocked(id uint, c *deploymentCounters, tms int64) []tsdb.Sample {
	dep := strconv.FormatUint(uint64(id), 10)
	var out []tsdb.Sample
	for class, count := range c.classTotals {
		out = append(out, tsdb.Sample{
			Metric: metricRequestsTotal,
			Labels: map[string]string{"deployment": dep, "class": string(class), "node": serverNodeLabel},
			Value:  float64(count),
			TimeMS: tms,
		})
	}
	out = append(out,
		tsdb.Sample{
			Metric: metricDurationSum,
			Labels: map[string]string{"deployment": dep, "node": serverNodeLabel},
			Value:  c.durationSumMs,
			TimeMS: tms,
		},
		tsdb.Sample{
			Metric: metricDurationCount,
			Labels: map[string]string{"deployment": dep, "node": serverNodeLabel},
			Value:  float64(c.durationCount),
			TimeMS: tms,
		},
		tsdb.Sample{
			Metric: metricInflight,
			Labels: map[string]string{"deployment": dep, "node": serverNodeLabel},
			Value:  float64(c.inflight),
			TimeMS: tms,
		},
	)
	prefix := dep + "\x00"
	for key, count := range a.routed {
		if len(key) > len(prefix) && key[:len(prefix)] == prefix {
			out = append(out, tsdb.Sample{Metric: metricRoutedTotal, Labels: map[string]string{"deployment": dep, "instance": key[len(prefix):], "node": serverNodeLabel}, Value: float64(count), TimeMS: tms})
		}
	}
	out = append(out, c.response.samples(dep, tms)...)
	out = append(out, a.pdSamplesLocked(id, tms)...)
	for key, count := range a.retries {
		if len(key) > len(prefix) && key[:len(prefix)] == prefix {
			out = append(out, tsdb.Sample{Metric: metricRetriesTotal, Labels: map[string]string{"deployment": dep, "reason": key[len(prefix):], "node": serverNodeLabel}, Value: float64(count), TimeMS: tms})
		}
	}
	return out
}

// PrometheusSamples renders every counter as of now, without touching any
// flush state: no dirty flag is read or cleared, no series is pruned, and
// nothing is enqueued to the sink. It is what the /metrics exposition writes,
// and it is deliberately the same numbers a flush would emit - these counters
// are cumulative for the life of the process, which is exactly Prometheus'
// counter contract, so a scrape needs no delta arithmetic of its own.
//
// Rendering under the lock is required rather than merely convenient: a
// histogram grows its bucket slice in place, so reading outside the lock
// would race with a Finish landing at the same moment.
func (a *Accountant) PrometheusSamples() []tsdb.Sample {
	if a == nil {
		return nil
	}
	tms := a.clock().UnixMilli()
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]tsdb.Sample, 0, len(a.counters)*24)
	for id, c := range a.counters {
		out = append(out, a.counterSamplesLocked(id, c, tms)...)
	}
	// The drop counter is otherwise only emitted by the flush that follows a
	// drop (accounting.go's lastEmittedDropped), so a scrape would miss it
	// until then - and a scraper has no other way to see that batches are
	// being discarded. Emitted at zero too, so a rule can assert it is zero
	// rather than merely absent.
	out = append(out, tsdb.Sample{
		Metric: metricAccountingDroppedTotal,
		Labels: map[string]string{"node": serverNodeLabel},
		Value:  float64(a.dropped.Load()),
		TimeMS: tms,
	})
	return out
}
