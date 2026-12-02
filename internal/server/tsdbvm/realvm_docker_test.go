//go:build docker

package tsdbvm

// Contract acceptance against a real VictoriaMetrics (docker): the SQLite
// semantics tsdbvm must reproduce — bucket-last-value, empty-as-[], latest
// with asOf bound — verified against the real query engine, not the loose
// fake. This is the ADR 0085 stage-2 gate for the read adapter before any
// wiring consumes it.
//
//	docker run -d --rm -p 18428:8428 victoriametrics/victoria-metrics:latest
//	TEST_VM_BASE=http://127.0.0.1:18428 go test -tags docker -count=1 \
//	  -run TestRealVM ./internal/server/tsdbvm/

import (
	"bytes"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/tsdb"
)

func realVMBase(t *testing.T) string {
	t.Helper()
	base := os.Getenv("TEST_VM_BASE")
	if base == "" {
		t.Skip("TEST_VM_BASE not set; start a VictoriaMetrics and point this at it")
	}
	return strings.TrimRight(base, "/")
}

func importLine(t *testing.T, base string, line string) {
	t.Helper()
	resp, err := http.Post(base+"/api/v1/import", "application/json", strings.NewReader(line))
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		t.Fatalf("import status %d: %s", resp.StatusCode, line)
	}
}

// waitForExportVisible polls the raw-sample export until the metric answers
// non-empty over the window. VM makes freshly imported samples queryable
// after a short visibility delay (measured ~2-3s on vmsingle); the contract
// under test is the read semantics once data is visible, so the test waits
// for visibility instead of racing it.
func waitForExportVisible(t *testing.T, query func() (int, error), want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if n, err := query(); err == nil && n >= want {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("samples did not become visible within %v", timeout)
}

func TestRealVMQueryRangeBucketsLastValue(t *testing.T) {
	base := realVMBase(t)
	// A unique series per run: the docker VM persists across test runs and
	// a reused name would mix a previous run's samples into this window.
	metric := fmt.Sprintf("ct_contract_%d", time.Now().UnixNano())
	r := New(Options{ReadPrivateHosts: func() []string { return []string{"127.0.0.1"} }})
	if err := r.Configure(base, nil); err != nil {
		t.Fatalf("configure: %v", err)
	}
	// Import four samples at >= step spacing (VM's query_range rollup aligns
	// buckets to start; samples closer together than the step collapse by
	// design, so the contract test uses production-like 1s+ spacing):
	// +1.0s=10, +2.0s=20, +2.5s=25 (same bucket as +2.0s? no - bucketed at
	// 2s boundary by our step), +3.0s=30.
	start := time.Now().UnixMilli() - 60_000
	// Align to a whole second so bucket math is unambiguous.
	start = start / 1000 * 1000
	ts := func(offset int64) int64 { return start + offset }
	importLine(t, base, fmt.Sprintf(`{"metric":{"__name__":%q,"node":"c1"},"values":[10,20,25,30],"timestamps":[%d,%d,%d,%d]}`,
		metric, ts(1000), ts(2000), ts(2500), ts(3000)))
	waitForExportVisible(t, func() (int, error) {
		got, err := r.QueryRange(metric, map[string]string{"node": "c1"}, start, start+4000, 1000)
		if err != nil {
			return 0, err
		}
		return len(got), nil
	}, 1, 15*time.Second)

	got, err := r.QueryRange(metric, map[string]string{"node": "c1"}, start, start+4000, 1000)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("series = %d, want 1: %+v", len(got), got)
	}
	pts := got[0].Points
	if len(pts) != 3 {
		t.Fatalf("points = %d, want 3: %+v", len(pts), pts)
	}
	want := []tsdb.Point{
		{TimeMS: (start + 1000) / 1000 * 1000, Value: 10},
		{TimeMS: (start + 2000) / 1000 * 1000, Value: 25},
		{TimeMS: (start + 3000) / 1000 * 1000, Value: 30},
	}
	for i, p := range pts {
		if p.TimeMS != want[i].TimeMS || math.Abs(p.Value-want[i].Value) > 1e-9 {
			t.Fatalf("point %d = %+v, want %+v", i, p, want[i])
		}
	}
}

func TestRealVMQueryLatestAndAsOf(t *testing.T) {
	base := realVMBase(t)
	metric := fmt.Sprintf("ct_latest_%d", time.Now().UnixNano())
	r := New(Options{ReadPrivateHosts: func() []string { return []string{"127.0.0.1"} }})
	if err := r.Configure(base, nil); err != nil {
		t.Fatalf("configure: %v", err)
	}
	start := time.Now().UnixMilli() - 120_000
	importLine(t, base, fmt.Sprintf(`{"metric":{"__name__":%q,"node":"l1"},"values":[1,6,12],"timestamps":[%d,%d,%d]}`,
		metric, start+10_000, start+60_000, start+120_000))
	waitForExportVisible(t, func() (int, error) {
		got, err := r.QueryLatest(metric, nil, start)
		if err != nil {
			return 0, err
		}
		return len(got), nil
	}, 1, 15*time.Second)

	got, err := r.QueryLatest(metric, nil, start)
	if err != nil {
		t.Fatalf("latest: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("latest = %+v, want 1 point", got)
	}
	if got[0].Value != 12 {
		t.Fatalf("latest value = %v, want 12 (newest)", got[0].Value)
	}

	// asOf bound: samples after it must never answer.
	got, err = r.QueryLatest(metric, nil, start, start+61_000)
	if err != nil {
		t.Fatalf("latest as-of: %v", err)
	}
	if len(got) != 1 || got[0].Value != 6 {
		t.Fatalf("as-of latest = %+v, want value 6", got)
	}
}

func TestRealVMEmptyIsNonNil(t *testing.T) {
	base := realVMBase(t)
	r := New(Options{ReadPrivateHosts: func() []string { return []string{"127.0.0.1"} }})
	if err := r.Configure(base, nil); err != nil {
		t.Fatalf("configure: %v", err)
	}
	got, err := r.QueryRange("ct_absent", nil, time.Now().UnixMilli()-60_000, time.Now().UnixMilli(), 1000)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("empty = %+v (nil=%v), want non-nil empty", got, got == nil)
	}
	_ = bytes.MinRead
}
