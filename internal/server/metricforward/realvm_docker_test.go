//go:build docker

package metricforward

// Acceptance gate for ADR 0085 stage 1 against a real VictoriaMetrics
// (docker): drive the Forwarder the way startMetricsForward wires it — both
// the raw hook (obsingest OnSamples) and the folded hook
// (OnQuantileSamples) feed one forwarder — and query VM back for the series
// the monitor pages read: the folded quantile gauges, the pass-through
// _sum/_count, a plain sample that rode the folded hook, and the raw
// _bucket series that rode the raw hook. Run with the repo's docker tag:
//
//	docker run -d --rm -p 18428:8428 victoriametrics/victoria-metrics:latest
//	TEST_VM_BASE=http://127.0.0.1:18428 go test -tags docker -count=1 \
//	  -run TestRealVM ./internal/server/metricforward/

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/obsingest"
	"aiseed.ai/aiseed/internal/server/tsdb"
)

func vmBase(t *testing.T) string {
	t.Helper()
	base := os.Getenv("TEST_VM_BASE")
	if base == "" {
		t.Skip("TEST_VM_BASE not set; start a VictoriaMetrics and point this at it")
	}
	return base
}

func TestRealVMMirrorCarriesFoldedGauges(t *testing.T) {
	base := vmBase(t)
	if resp, err := http.Get(base + "/health"); err != nil || resp.StatusCode != 200 {
		t.Fatalf("VM not healthy at %s: %v", base, err)
	} else {
		resp.Body.Close()
	}

	fwd := New(Options{ReadPrivateHosts: func() []string {
		// A local docker VM is a loopback host; the SSRF guard needs its
		// host (IP, CIDR or hostname — not a URL) allow-listed the way the
		// server wiring does for approved hosts.
		return []string{"127.0.0.1"}
	}})
	if err := fwd.Configure(Config{Enabled: true, Endpoint: base}); err != nil {
		t.Fatalf("configure: %v", err)
	}
	t.Cleanup(fwd.Close)

	// The wiring startMetricsForward performs (app/metric_forward.go):
	// both ingest hooks feed the one forwarder.
	p := obsingest.New(obsingest.Stores{TSDB: discardStore{}})
	p.OnSamples(fwd.Observe)
	p.OnQuantileSamples(fwd.Observe)

	// obsingest.New writes on the caller's goroutine (synchronous path):
	// each IngestMetrics call is one writeMetricsBatch, so tick 1 seeds the
	// bucket vector and tick 2 emits gauges — no flush pacing needed.
	les := []string{"0.1", "0.5", "1", "2", "5", "+Inf"}
	now := time.Now().UnixMilli()
	p.IngestMetrics("node-accept", protoOf(bucketBatch("aiseed_infer_ttft_seconds", "inst-accept", les, []float64{2, 5, 8, 9, 10, 10}, now-2000)))
	tick2 := append(bucketBatch("aiseed_infer_ttft_seconds", "inst-accept", les, []float64{3, 9, 15, 18, 20, 20}, now),
		tsdb.Sample{Metric: "aiseed_node_cpu_busy_percent", Labels: map[string]string{"node": "accept-1"}, Value: 11.5, TimeMS: now})
	p.IngestMetrics("node-accept", protoOf(tick2))

	// The forwarder ships on its own goroutine; wait for both hooks'
	// payloads with no loss.
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		st := fwd.Status()
		if st.Failed == 0 && st.Dropped == 0 && st.Forwarded >= 32 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	st := fwd.Status()
	if st.Failed != 0 || st.Dropped != 0 {
		t.Fatalf("forwarder status: %+v", st)
	}

	q := func(expr string) []map[string]string {
		t.Helper()
		resp, err := http.Get(base + "/api/v1/query_range?" + url.Values{
			"query": {expr},
			"start": {fmt.Sprintf("%d", time.Now().Unix()-300)},
			"end":   {fmt.Sprintf("%d", time.Now().Unix()+120)},
			"step":  {"15s"},
		}.Encode())
		if err != nil {
			t.Fatalf("query %q: %v", expr, err)
		}
		defer resp.Body.Close()
		var out struct {
			Status string `json:"status"`
			Data   struct {
				Result []struct {
					Metric map[string]string `json:"metric"`
				} `json:"result"`
			} `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode %q: %v", expr, err)
		}
		if out.Status != "success" {
			t.Fatalf("query %q status: %s", expr, out.Status)
		}
		var metrics []map[string]string
		for _, r := range out.Data.Result {
			metrics = append(metrics, r.Metric)
		}
		return metrics
	}

	// 1. The series filterQuantile reads: folded quantile gauges.
	gauges := q(`aiseed_infer_ttft_seconds{quantile=~"0.5|0.95|0.99", instance="inst-accept"}`)
	if len(gauges) < 3 {
		t.Fatalf("VM lacks the folded quantile gauges the monitor reads (want >=3, got %d): %+v", len(gauges), gauges)
	}
	// 2. Pass-through counters.
	if got := q(`aiseed_infer_ttft_seconds_count{instance="inst-accept"}`); len(got) == 0 {
		t.Fatal("VM lacks _count")
	}
	// 3. A plain sample riding the folded hook.
	if got := q(`aiseed_node_cpu_busy_percent{node="accept-1"}`); len(got) == 0 {
		t.Fatal("VM lacks the plain node sample forwarded via the folded hook")
	}
	// 4. Raw buckets riding the raw hook (external tools read these).
	if got := q(`aiseed_infer_ttft_seconds_bucket{instance="inst-accept", le="2"}`); len(got) == 0 {
		t.Fatal("VM lacks the raw _bucket series forwarded via the raw hook")
	}
	t.Logf("folded gauges in VM: %+v", gauges)
}

// protoOf converts to the proto sample type obsingest.IngestMetrics takes.
func protoOf(batch []tsdb.Sample) []proto.MetricSample {
	out := make([]proto.MetricSample, 0, len(batch))
	for _, s := range batch {
		out = append(out, proto.MetricSample{Metric: s.Metric, Labels: s.Labels, Value: s.Value, TimeMS: s.TimeMS})
	}
	return out
}

// discardStore absorbs writes; acceptance asserts on the VM side.
type discardStore struct{}

func (discardStore) WriteBatch([]tsdb.Sample) error { return nil }
func (discardStore) QueryRange(string, map[string]string, int64, int64, int64) ([]tsdb.Series, error) {
	return nil, nil
}
func (discardStore) QueryLatest(string, map[string]string, int64, ...int64) ([]tsdb.LatestPoint, error) {
	return nil, nil
}
func (discardStore) Retain(context.Context, int64) error { return nil }
func (discardStore) Close() error                        { return nil }

// bucketBatch mirrors obsingest's test helper (cumulative buckets, +Inf last).
func bucketBatch(family, instance string, les []string, counts []float64, tsMS int64) []tsdb.Sample {
	out := make([]tsdb.Sample, 0, len(les)+2)
	for i, le := range les {
		out = append(out, tsdb.Sample{
			Metric:  family + "_bucket",
			Labels:  map[string]string{"instance": instance, "node": "n1", "le": le},
			Value:   counts[i],
			TimeMS:  tsMS,
		})
	}
	out = append(out, tsdb.Sample{Metric: family + "_sum", Labels: map[string]string{"instance": instance, "node": "n1"}, Value: counts[len(counts)-1] * 0.7, TimeMS: tsMS})
	out = append(out, tsdb.Sample{Metric: family + "_count", Labels: map[string]string{"instance": instance, "node": "n1"}, Value: counts[len(counts)-1], TimeMS: tsMS})
	return out
}
