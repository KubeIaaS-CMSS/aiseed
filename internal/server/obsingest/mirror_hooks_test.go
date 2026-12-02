package obsingest

import (
	"context"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/tsdb"
)

// waitForCondition polls the store until cond passes on its samples or the
// deadline passes, returning the last observed slice.
func waitForCondition(t *testing.T, store *fakeTSDBStore, timeout time.Duration, cond func([]tsdb.Sample) bool) []tsdb.Sample {
	t.Helper()
	deadline := time.After(timeout)
	for {
		got := store.samples()
		if cond(got) {
			return got
		}
		select {
		case <-deadline:
			return got
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func countMetric(samples []tsdb.Sample, metric string) int {
	n := 0
	for _, s := range samples {
		if s.Metric == metric {
			n++
		}
	}
	return n
}

func countGauges(samples []tsdb.Sample, family string) int {
	n := 0
	for _, s := range samples {
		if s.Metric == family && s.Labels["quantile"] != "" {
			n++
		}
	}
	return n
}

// TestOnQuantileSamplesSeesFoldedShapeNotRawBuckets pins the two mirror hooks
// to their contract (ADR 0085): onSamples sees the raw batch (deployment
// labels resolved, histogram _bucket samples still present) while
// onQuantileSamples sees exactly what writeMetricsBatch writes to the tsdb —
// the same batch with buckets folded into quantile gauges. A mirror that
// forwards only the raw shape cannot answer the series the monitor pages
// read (filterQuantile over quantile gauges), so the folded hook must carry:
// no _bucket samples, the plain samples unchanged, and quantile gauges where
// the buckets produced them.
func TestOnQuantileSamplesSeesFoldedShapeNotRawBuckets(t *testing.T) {
	store := &fakeTSDBStore{}
	var raw, folded [][]tsdb.Sample
	o := &Pipeline{
		tsdb: store, now: time.Now, deployCache: map[string]deploymentLookup{},
		bucketState:  map[string]*bucketVector{},
		metricsQueue: make(chan []tsdb.Sample, 4),
		resolveDeployment: func(instanceUUID string) (uint, bool, bool) {
			return 7, true, true
		},
	}
	o.OnSamples(func(b []tsdb.Sample) { raw = append(raw, b) })
	o.OnQuantileSamples(func(b []tsdb.Sample) { folded = append(folded, b) })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { o.RunMetrics(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	// les mirror the agent contract's cumulative buckets, +Inf last: a
	// family missing its +Inf bucket is rejected for the tick (see
	// foldBucketGroup), which is also why counts[len-1] is the total.
	les := []string{"0.1", "0.5", "1", "2", "5", "+Inf"}
	// Two ticks, enqueued one flush interval apart: the batcher coalesces
	// batches within one flush window, and coalesceBuckets keeps only the
	// newest le sample per group — a single batch carrying both ticks would
	// reseed the bucket vector instead of computing a delta. Real ingest
	// (10s agent ticks) never merges two ticks of one family into one
	// flush, so the test paces them like production does.
	tick1 := bucketBatch(ttftFamily, "inst-1", les, []float64{2, 5, 8, 9, 10, 10}, 1000)
	tick1 = append(tick1, tsdb.Sample{Metric: "m", Labels: map[string]string{"instance": "inst-1"}, Value: 1, TimeMS: 1000})
	o.metricsQueue <- tick1
	waitForCondition(t, store, 2*time.Second, func(s []tsdb.Sample) bool {
		return countMetric(s, "m") == 1
	}) // tick 1 flushed (seeds the vector)
	tick2 := bucketBatch(ttftFamily, "inst-1", les, []float64{3, 9, 15, 18, 20, 20}, 2000)
	tick2 = append(tick2, tsdb.Sample{Metric: "m", Labels: map[string]string{"instance": "inst-1"}, Value: 2, TimeMS: 2000})
	o.metricsQueue <- tick2

	// The tsdb must see both ticks folded (2 plain samples + tick 2's gauges).
	got := waitForCondition(t, store, 2*time.Second, func(s []tsdb.Sample) bool {
		// Done when tick 2's plain sample is written and its gauges exist.
		return countMetric(s, "m") == 2 && countGauges(s, ttftFamily) > 0
	})
	var plain int
	for _, s := range got {
		if s.Metric == "m" {
			plain++
		}
		if s.Metric == ttftFamily+"_bucket" {
			t.Fatalf("a _bucket sample reached tsdb: %+v", s)
		}
	}
	if plain != 2 {
		t.Fatalf("plain samples written = %d, want 2: %+v", plain, got)
	}

	// The batcher may coalesce the two queued ticks into one flush batch
	// (metricsIngestFlushEvery) — hooks fire per flush, not per enqueue.
	// Both hooks must see the same number of batches, and each folded batch
	// must contain no buckets while the raw counterpart (when present) has
	// them. Collect all samples from all hook batches to assert shapes.
	if len(raw) == 0 || len(folded) == 0 {
		t.Fatalf("hooks saw %d raw, %d folded batches, want at least 1 each", len(raw), len(folded))
	}
	if len(raw) != len(folded) {
		t.Fatalf("raw and folded hooks saw %d vs %d batches, want equal", len(raw), len(folded))
	}

	// Raw hook: buckets present, deployment label resolved.
	rawSawBucket := false
	for _, b := range raw {
		for _, s := range b {
			if s.Metric == ttftFamily+"_bucket" {
				rawSawBucket = true
				if s.Labels["deployment"] != "7" {
					t.Fatalf("raw hook sample without resolved deployment label: %+v", s)
				}
			}
		}
	}
	if !rawSawBucket {
		t.Fatalf("onSamples did not see the raw _bucket samples: %+v", raw)
	}

	// Folded hook: no buckets, plain sample intact, quantile gauges present
	// with a deployment label.
	var gaugeCount int
	for _, b := range folded {
		for _, s := range b {
			if s.Metric == ttftFamily+"_bucket" {
				t.Fatalf("onQuantileSamples saw a raw bucket sample: %+v", s)
			}
			if s.Metric == ttftFamily && s.Labels["quantile"] != "" {
				gaugeCount++
				if s.Labels["deployment"] != "7" {
					t.Fatalf("folded gauge without deployment label: %+v", s)
				}
			}
			if s.Metric == "m" && s.Labels["deployment"] != "7" {
				t.Fatalf("folded plain sample without deployment label: %+v", s)
			}
		}
	}
	if gaugeCount == 0 {
		t.Fatalf("onQuantileSamples saw no quantile gauge, want tick 2's gauges: %+v", folded)
	}
}

// TestOnQuantileSamplesFallsBackToWrittenShape pins the mirror invariant
// when no hook is set: the written batch equals what a consumer would see,
// i.e. the hook arrangement cannot reorder or drop writes. It drives the
// synchronous path (queue nil) to cover that construction too.
func TestOnQuantileSamplesFallsBackToWrittenShape(t *testing.T) {
	store := &fakeTSDBStore{}
	o := &Pipeline{
		tsdb: store, now: time.Now, deployCache: map[string]deploymentLookup{},
		bucketState: map[string]*bucketVector{},
	}
	var folded [][]tsdb.Sample
	o.OnQuantileSamples(func(b []tsdb.Sample) { folded = append(folded, b) })

	// les mirror the agent contract's cumulative buckets, +Inf last: a
	// family missing its +Inf bucket is rejected for the tick (see
	// foldBucketGroup), which is also why counts[len-1] is the total.
	les := []string{"0.1", "0.5", "1", "2", "5", "+Inf"}
	batch := bucketBatch(ttftFamily, "inst-1", les, []float64{2, 5, 8, 9, 10, 10}, 1000)
	samples := make([]proto.MetricSample, 0, len(batch))
	for _, s := range batch {
		samples = append(samples, proto.MetricSample{Metric: s.Metric, Labels: s.Labels, Value: s.Value, TimeMS: s.TimeMS})
	}
	o.IngestMetrics("node-1", samples)
	// Synchronous path: the hook fires on the first tick even though it
	// emits no gauges (only _sum/_count pass through), and the store's
	// write must be the same shape the hook saw - no buckets.
	if len(folded) != 1 {
		t.Fatalf("folded batches = %d, want 1 (first tick emits no gauges; hook still fires)", len(folded))
	}
	written := store.samples()
	if len(written) == 0 {
		t.Fatal("nothing written to tsdb on the synchronous path")
	}
	if len(written) != len(folded[0]) {
		t.Fatalf("tsdb write has %d samples, folded hook saw %d: mirror invariant broken", len(written), len(folded[0]))
	}
	for _, s := range written {
		if s.Metric == ttftFamily+"_bucket" {
			t.Fatalf("tsdb write differs from folded shape (bucket present): %+v", s)
		}
	}
}
