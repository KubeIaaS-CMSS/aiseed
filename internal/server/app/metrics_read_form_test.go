package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/tsdb"
	"aiseed.ai/aiseed/internal/server/tsdbvm"
)

func fmtInt(v int64) string { return strconv.FormatInt(v, 10) }

func TestParseMetricsReadSource(t *testing.T) {
	cases := []struct {
		in   string
		want metricsReadSource
		ok   bool
	}{
		{"", readSourceSQLite, true},
		{"sqlite", readSourceSQLite, true},
		{" SQLite ", readSourceSQLite, true},
		{"vm", readSourceVM, true},
		{"shadow", readSourceShadow, true},
		{"mysql", "", false},
		{"prometheus", "", false},
	}
	for _, c := range cases {
		got, ok := parseMetricsReadSource(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Fatalf("parse(%q) = %v, %v; want %v, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

// TestAssembleMetricsReadForm pins the three forms' assembly: sqlite is the
// pipeline's own store with no reader; vm wraps reads in Combined while the
// embedded store keeps the writes; shadow attaches the compare sampler and
// leaves reads on the embedded store.
func TestAssembleMetricsReadForm(t *testing.T) {
	obs, err := openObservability(&Config{}, t.TempDir())
	if err != nil {
		t.Fatalf("openObservability: %v", err)
	}
	t.Cleanup(func() { obs.Close() })
	private := func() []string { return nil }

	form, err := assembleMetricsReadForm(Config{}, obs, private)
	if err != nil {
		t.Fatalf("sqlite form: %v", err)
	}
	if form.reader != nil || form.shadow != nil || form.store != obs.TSDB() {
		t.Fatalf("sqlite form = %+v, want the embedded store bare", form)
	}

	form, err = assembleMetricsReadForm(Config{MetricsReadSource: "vm"}, obs, private)
	if err != nil {
		t.Fatalf("vm form: %v", err)
	}
	if form.reader == nil || form.shadow != nil {
		t.Fatalf("vm form = %+v, want a reader, no shadow", form)
	}
	if _, ok := form.store.(*tsdbvm.Combined); !ok {
		t.Fatalf("vm form store = %T, want *tsdbvm.Combined", form.store)
	}

	form, err = assembleMetricsReadForm(Config{MetricsReadSource: "shadow"}, obs, private)
	if err != nil {
		t.Fatalf("shadow form: %v", err)
	}
	if form.reader == nil || form.shadow == nil || form.store != obs.TSDB() {
		t.Fatalf("shadow form = %+v, want embedded reads + reader + sampler", form)
	}

	if _, err := assembleMetricsReadForm(Config{MetricsReadSource: "mysql"}, obs, private); err == nil {
		t.Fatal("invalid source accepted")
	} else if !strings.Contains(err.Error(), "mysql") {
		t.Fatalf("invalid source error = %v", err)
	}
}

// TestShadowCompareCountsDivergence drives the sampler's round by hand with
// two fake VM answers — one equal to the truth, one diverging — and checks
// the counters move the acceptance way.
func TestShadowCompareCountsDivergence(t *testing.T) {
	// Both sides must agree on the sample instant: the sampler compares
	// timestamps exactly, so the truth store and the fake VM share `at`.
	at := time.Now().Add(-time.Minute)
	// A fake VM that answers a fixed body for every export call.
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/export" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		q := r.URL.Query()
		metric := strings.TrimSuffix(q.Get("match[]"), "{}")
		ts := at.UnixMilli()
		var body string
		switch {
		case strings.Contains(metric, "equal"):
			body = `{"metric":{"__name__":"` + metric + `","node":"n1"},"values":[42],"timestamps":[` + fmtInt(ts) + `]}` + "\n"
		case strings.Contains(metric, "diverge"):
			body = `{"metric":{"__name__":"` + metric + `","node":"n1"},"values":[7],"timestamps":[` + fmtInt(ts) + `]}` + "\n"
		default:
			body = ""
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(fake.Close)

	reader := tsdbvm.New(tsdbvm.Options{ReadPrivateHosts: func() []string { return []string{"127.0.0.1"} }})
	if err := reader.Configure(fake.URL, nil); err != nil {
		t.Fatalf("configure: %v", err)
	}

	// The truth store: both probe families read 42 at the shared instant.
	truth := &fixedLatestStore{value: 42, at: at}
	s := newShadowCompare(truth, reader)
	s.probes = []shadowProbe{{metric: "shadow_equal"}, {metric: "shadow_diverge"}}

	s.round(time.Now())
	compared, diverged, errored := s.counts()
	if compared != 2 {
		t.Fatalf("compared = %d, want 2", compared)
	}
	if diverged != 1 {
		t.Fatalf("diverged = %d, want 1 (the diverge family only)", diverged)
	}
	if errored != 0 {
		t.Fatalf("errored = %d, want 0", errored)
	}
}

// fixedLatestStore answers every QueryLatest with one point.
type fixedLatestStore struct {
	value float64
	at    time.Time
}

func (f *fixedLatestStore) WriteBatch([]tsdb.Sample) error { return nil }
func (f *fixedLatestStore) QueryRange(string, map[string]string, int64, int64, int64) ([]tsdb.Series, error) {
	return nil, nil
}
func (f *fixedLatestStore) QueryLatest(metric string, _ map[string]string, sinceMS int64, _ ...int64) ([]tsdb.LatestPoint, error) {
	return []tsdb.LatestPoint{{Labels: map[string]string{"__name__": metric, "node": "n1"}, Value: f.value, TimeMS: f.at.UnixMilli()}}, nil
}
func (f *fixedLatestStore) Retain(context.Context, int64) error { return nil }
func (f *fixedLatestStore) Close() error                        { return nil }
