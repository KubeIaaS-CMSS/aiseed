package proxy

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/tsdb"
)

// A scrape renders the counters without consuming the flush cycle: dirty is
// what tells the next flush that a deployment has counts to emit, so a scrape
// that cleared it would silently drop those counts from the store.
func TestPrometheusSamplesLeaveFlushStateAlone(t *testing.T) {
	a := newAccountant(nil, 4, nil)
	a.now = func() time.Time { return time.Unix(1700000000, 0) }
	a.Dispatch(7)
	a.Finish(7, 200, time.Second)

	if got := a.PrometheusSamples(); len(got) == 0 {
		t.Fatal("PrometheusSamples is empty after a finished request")
	}
	ids, samples := a.snapshotAndClearDirty()
	if len(ids) != 1 || ids[0] != 7 {
		t.Fatalf("snapshotAndClearDirty ids = %v, want [7]: a scrape must not clear dirty", ids)
	}
	if len(samples) == 0 {
		t.Fatal("snapshotAndClearDirty samples are empty: a scrape consumed the counters")
	}
}

func TestWritePrometheusExposition(t *testing.T) {
	a := newAccountant(nil, 4, nil)
	a.now = func() time.Time { return time.Unix(1700000000, 0) }
	a.Dispatch(7)
	a.FinishResponse(7, 200, 1500*time.Millisecond, responseStats{
		observed: true, usage: true, prompt: 12, completion: 34,
		hasFirstToken: true, firstToken: 400 * time.Millisecond,
	}, nil)
	// One still in flight, so the gauge has a non-zero value to report.
	a.Dispatch(7)

	var buf bytes.Buffer
	if err := (&Proxy{acct: a}).WritePrometheus(&buf); err != nil {
		t.Fatalf("WritePrometheus: %v", err)
	}
	out := buf.String()

	for _, want := range []string{
		"# TYPE aiseed_proxy_requests_total counter",
		`aiseed_proxy_requests_total{class="2xx",deployment="7",node="server"} 1`,
		"# TYPE aiseed_proxy_request_duration_ms histogram",
		`aiseed_proxy_request_duration_ms_bucket{deployment="7",le="1000",node="server"} 0`,
		`aiseed_proxy_request_duration_ms_bucket{deployment="7",le="2500",node="server"} 1`,
		`aiseed_proxy_request_duration_ms_bucket{deployment="7",le="+Inf",node="server"} 1`,
		`aiseed_proxy_request_duration_ms_sum{deployment="7",node="server"} 1500`,
		`aiseed_proxy_request_duration_ms_count{deployment="7",node="server"} 1`,
		"# TYPE aiseed_proxy_ttft_ms histogram",
		`aiseed_proxy_ttft_ms_bucket{deployment="7",le="250",node="server"} 0`,
		`aiseed_proxy_ttft_ms_bucket{deployment="7",le="500",node="server"} 1`,
		"# TYPE aiseed_proxy_requests_inflight gauge",
		`aiseed_proxy_requests_inflight{deployment="7",node="server"} 1`,
		`aiseed_proxy_prompt_tokens_total{deployment="7",node="server"} 12`,
		`aiseed_proxy_completion_tokens_total{deployment="7",node="server"} 34`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in exposition:\n%s", want, out)
		}
	}

	// A histogram family is declared once, for its base name, and its _sum and
	// _count are not declared as separate counters.
	if n := strings.Count(out, "# TYPE aiseed_proxy_request_duration_ms histogram"); n != 1 {
		t.Errorf("histogram declared %d times, want 1:\n%s", n, out)
	}
	for _, unwanted := range []string{
		"# TYPE aiseed_proxy_request_duration_ms_sum",
		"# TYPE aiseed_proxy_request_duration_ms_count",
		"# TYPE aiseed_proxy_request_duration_ms_bucket",
	} {
		if strings.Contains(out, unwanted) {
			t.Errorf("histogram member declared separately: %q", unwanted)
		}
	}
}

// The output must be stable between two scrapes of unchanged counters: a diff
// of two responses then shows what changed in the numbers, not in the order.
func TestWritePrometheusIsStable(t *testing.T) {
	a := newAccountant(nil, 4, nil)
	a.now = func() time.Time { return time.Unix(1700000000, 0) }
	for _, id := range []uint{3, 1, 2} {
		a.Dispatch(id)
		a.Finish(id, 200, time.Second)
	}
	var first, second bytes.Buffer
	if err := writePrometheusText(&first, a.PrometheusSamples()); err != nil {
		t.Fatalf("first render: %v", err)
	}
	if err := writePrometheusText(&second, a.PrometheusSamples()); err != nil {
		t.Fatalf("second render: %v", err)
	}
	if first.String() != second.String() {
		t.Fatalf("two renders of the same counters differ:\n%s\n---\n%s", first.String(), second.String())
	}
}

// A nil accountant must leave a usable endpoint rather than panicking: a Proxy
// assembled without accounting still serves /metrics, with the gateway's own
// operational series and no accounting ones.
func TestWritePrometheusWithoutAccountant(t *testing.T) {
	var buf bytes.Buffer
	if err := (&Proxy{}).WritePrometheus(&buf); err != nil {
		t.Fatalf("WritePrometheus: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"aiseed_proxy_routing_loaded{node=\"server\"} 0",
		"aiseed_proxy_wake_held_limit{node=\"server\"} 4096",
		"# TYPE aiseed_proxy_body_memory_bytes gauge",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in exposition:\n%s", want, out)
		}
	}
	if strings.Contains(out, "aiseed_proxy_requests_total") {
		t.Errorf("exposition without an accountant carries accounting series:\n%s", out)
	}
}

// A sum/count pair with no bucket is not a histogram: each half stands alone
// and must be typed as the counter it is, or rate() over it is refused.
func TestWritePrometheusTypesSumWithoutBucketsAsCounter(t *testing.T) {
	a := newAccountant(nil, 4, nil)
	a.now = func() time.Time { return time.Unix(1700000000, 0) }
	a.RecordPDPrefill(7, time.Second, "")

	var buf bytes.Buffer
	if err := (&Proxy{acct: a}).WritePrometheus(&buf); err != nil {
		t.Fatalf("WritePrometheus: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"# TYPE aiseed_proxy_pd_prefill_duration_ms_sum counter",
		"# TYPE aiseed_proxy_pd_prefill_duration_ms_count counter",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in exposition:\n%s", want, out)
		}
	}
}

// The drop counter is present at zero even before anything is dropped, so a
// rule can assert it is zero instead of treating an absent series as healthy.
func TestWritePrometheusAlwaysExposesTheDropCounter(t *testing.T) {
	a := newAccountant(nil, 4, nil)
	a.now = func() time.Time { return time.Unix(1700000000, 0) }

	var buf bytes.Buffer
	if err := (&Proxy{acct: a}).WritePrometheus(&buf); err != nil {
		t.Fatalf("WritePrometheus: %v", err)
	}
	if !strings.Contains(buf.String(), `aiseed_proxy_accounting_dropped_total{node="server"} 0`) {
		t.Fatalf("drop counter missing at zero:\n%s", buf.String())
	}
}

func TestPrometheusEscapesLabelValues(t *testing.T) {
	sample := tsdb.Sample{Metric: "m", Labels: map[string]string{"reason": `a"b\c` + "\n" + "d"}, Value: 1}
	got := prometheusSample(sample)
	want := `m{reason="a\"b\\c\nd"} 1` + "\n"
	if got != want {
		t.Fatalf("prometheusSample = %q, want %q", got, want)
	}
}
