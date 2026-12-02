package tsdbvm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"aiseed.ai/aiseed/internal/server/tsdb"
)

// fakeVM answers /api/v1/query_range like VictoriaMetrics: parses the
// selector loosely (metric name + label matchers), returns the scripted
// series, and records requests for assertion.
type fakeVM struct {
	server  *httptest.Server
	present map[string][]vmSeries // keyed by metric name
	mu      sync.Mutex
	queries []url.Values
}

func newFakeVM(t *testing.T) *fakeVM {
	t.Helper()
	v := &fakeVM{present: map[string][]vmSeries{}}
	v.server = httptest.NewServer(http.HandlerFunc(v.serve))
	t.Cleanup(v.server.Close)
	return v
}

func (v *fakeVM) serve(w http.ResponseWriter, r *http.Request) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.queries = append(v.queries, r.URL.Query())
	if r.URL.Path != "/api/v1/export" || r.Method != http.MethodGet {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	q := r.URL.Query()
	expr := q.Get("match[]")
	// Loose parse: "metric" or 'metric{k="v",...}'.
	metric := expr
	var matchParts []string
	if i := strings.Index(expr, "{"); i >= 0 {
		metric = expr[:i]
		matchParts = strings.Split(strings.TrimSuffix(expr[i+1:], "}"), ",")
	}
	startMS, _ := strconv.ParseInt(q.Get("start"), 10, 64)
	endMS, _ := strconv.ParseInt(q.Get("end"), 10, 64)
	series, ok := v.present[metric]
	if !ok {
		return
	}
	for _, s := range series {
		match := true
		for _, p := range matchParts {
			if p == "" {
				continue
			}
			kv := strings.SplitN(p, "=", 2)
			if len(kv) != 2 {
				continue
			}
			want := strings.Trim(kv[1], `"`)
			if s.Metric[kv[0]] != want {
				match = false
			}
		}
		if !match {
			continue
		}
		// Window filter on raw samples, the export semantics.
		var vals []json.RawMessage
		var ts []int64
		for i, v := range s.Values {
			ms := int64(s.Timestamps[i])
			if ms < startMS || ms > endMS {
				continue
			}
			ts = append(ts, ms)
			vals = append(vals, json.RawMessage(strconv.FormatFloat(v, 'f', -1, 64)))
		}
		if len(ts) == 0 {
			continue
		}
		line := struct {
			Metric     map[string]string `json:"metric"`
			Values     []json.RawMessage `json:"values"`
			Timestamps []int64           `json:"timestamps"`
		}{Metric: s.Metric, Values: vals, Timestamps: ts}
		b, err := json.Marshal(line)
		if err != nil {
			continue
		}
		w.Write(append(b, '\n'))
	}
}

func newTestReader(t *testing.T, v *fakeVM) *Reader {
	t.Helper()
	r := New(Options{ReadPrivateHosts: func() []string { return []string{"127.0.0.1"} }})
	if err := r.Configure(v.server.URL, nil); err != nil {
		t.Fatalf("configure: %v", err)
	}
	return r
}

// seriesOf builds one series; pairs are [unixMS, value].
func seriesOf(labels map[string]string, pairs ...[2]float64) vmSeries {
	s := vmSeries{Metric: labels, Values: make([]float64, 0, len(pairs)), Timestamps: make([]float64, 0, len(pairs))}
	for _, p := range pairs {
		s.Timestamps = append(s.Timestamps, p[0])
		s.Values = append(s.Values, p[1])
	}
	return s
}

// TestQueryRangeBucketsLastValuePerStep pins the SQLite bucketing contract:
// points collapse to (ts/step)*step keeping the LAST value in the bucket,
// in time order.
func TestQueryRangeBucketsLastValuePerStep(t *testing.T) {
	v := newFakeVM(t)
	// Raw samples in unix ms (export semantics): 1000 -> bucket 1000ms,
	// 2400 and 2900 -> bucket 2000ms (last wins), 3100 -> bucket 3000ms.
	v.present["m"] = []vmSeries{seriesOf(
		map[string]string{"__name__": "m", "node": "n1"},
		[2]float64{1000, 10},
		[2]float64{2400, 20},
		[2]float64{2900, 25},
		[2]float64{3100, 30},
	)}
	r := newTestReader(t, v)
	got, err := r.QueryRange("m", map[string]string{"node": "n1"}, 0, 4000, 1000)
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
	want := []tsdb.Point{{TimeMS: 1000, Value: 10}, {TimeMS: 2000, Value: 25}, {TimeMS: 3000, Value: 30}}
	for i, p := range pts {
		if p != want[i] {
			t.Fatalf("point %d = %+v, want %+v", i, p, want[i])
		}
	}
}

// TestQueryRangeEmptyIsNonNil asserts the wire contract: no matching series
// marshals to [] not null.
func TestQueryRangeEmptyIsNonNil(t *testing.T) {
	v := newFakeVM(t)
	r := newTestReader(t, v)
	got, err := r.QueryRange("nope", nil, 0, 1000, 1000)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("empty result = %+v (%v), want non-nil empty", got, got == nil)
	}
}

// TestQueryLatestReturnsNewestPerSeries pins the "newest at or after since"
// semantics: the last raw sample in the window is the answer, per series.
func TestQueryLatestReturnsNewestPerSeries(t *testing.T) {
	v := newFakeVM(t)
	v.present["m"] = []vmSeries{
		seriesOf(map[string]string{"__name__": "m", "node": "n1"}, [2]float64{10_000, 1}, [2]float64{60_000, 6}),
		seriesOf(map[string]string{"__name__": "m", "node": "n2"}, [2]float64{20_000, 2}),
	}
	r := newTestReader(t, v)
	got, err := r.QueryLatest("m", nil, 0)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("points = %d, want 2: %+v", len(got), got)
	}
	byNode := map[string]tsdb.LatestPoint{}
	for _, p := range got {
		byNode[p.Labels["node"]] = p
	}
	if byNode["n1"].Value != 6 || byNode["n1"].TimeMS != 60_000 {
		t.Fatalf("n1 latest = %+v, want value 6 at 60s", byNode["n1"])
	}
	if byNode["n2"].Value != 2 {
		t.Fatalf("n2 latest = %+v, want value 2", byNode["n2"])
	}
}

// TestQueryLatestAsOfBoundsTheRead pins the optional asOfMS: samples after it
// must not answer the query.
func TestQueryLatestAsOfBoundsTheRead(t *testing.T) {
	v := newFakeVM(t)
	v.present["m"] = []vmSeries{seriesOf(
		map[string]string{"__name__": "m"},
		[2]float64{10_000, 1},
		[2]float64{60_000, 6},
		[2]float64{120_000, 12},
	)}
	r := newTestReader(t, v)
	got, err := r.QueryLatest("m", nil, 0, 61_000)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(got) != 1 || got[0].Value != 6 || got[0].TimeMS != 60_000 {
		t.Fatalf("as-of latest = %+v, want value 6 at 60s", got)
	}
}

// TestNotConfiguredRefuses pin the disabled state: queries answer
// ErrNotConfigured, never an empty success that would read as "no data".
func TestNotConfiguredRefuses(t *testing.T) {
	r := New(Options{})
	if _, err := r.QueryRange("m", nil, 0, 1, 1); err != ErrNotConfigured {
		t.Fatalf("QueryRange err = %v, want ErrNotConfigured", err)
	}
	if _, err := r.QueryLatest("m", nil, 0); err != ErrNotConfigured {
		t.Fatalf("QueryLatest err = %v, want ErrNotConfigured", err)
	}
}

// TestStepMustBePositive mirrors the SQLite validation.
func TestStepMustBePositive(t *testing.T) {
	r := newTestReader(t, newFakeVM(t))
	if _, err := r.QueryRange("m", nil, 0, 100, 0); err == nil {
		t.Fatal("stepMS 0 accepted")
	}
}

// TestCombinedDelegates pins the vm-form store: writes to SQLite, reads
// from VM, Retain a no-op that never touches the writer's data.
func TestCombinedDelegates(t *testing.T) {
	v := newFakeVM(t)
	v.present["m"] = []vmSeries{seriesOf(map[string]string{"__name__": "m"}, [2]float64{1000, 5})}
	mem := &memStore{}
	c := NewCombined(mem, newTestReader(t, v))
	if err := c.WriteBatch([]tsdb.Sample{{Metric: "m", Value: 1, TimeMS: 1000}}); err != nil {
		t.Fatalf("write: %v", err)
	}
	if len(mem.written) != 1 {
		t.Fatalf("combined wrote to VM reader instead of the store: %d", len(mem.written))
	}
	got, err := c.QueryRange("m", nil, 0, 2000, 1000)
	if err != nil || len(got) != 1 || len(got[0].Points) != 1 {
		t.Fatalf("combined read = %+v, %v", got, err)
	}
	if err := c.Retain(nil, 0); err != nil {
		t.Fatalf("retain: %v", err)
	}
	if mem.retained {
		t.Fatal("combined Retain touched the SQLite store's data")
	}
}

// TestSelectorEscapes pins the selector builder: metric plus exact matchers
// inside braces, values escaped as MetricsQL string literals.
func TestSelectorEscapes(t *testing.T) {
	got := selector(`m`, map[string]string{"b": `x"y\z`, "a": "1"})
	if got != `m{a="1",b="x\"y\\z"}` {
		t.Fatalf("selector = %s", got)
	}
	if got := selector("m", nil); got != "m" {
		t.Fatalf("bare selector = %s", got)
	}
}

// TestMatcherMismatchesAreFiltered asserts the exact-match check stays
// authoritative even if the loose server sent more.
func TestMatcherMismatchesAreFiltered(t *testing.T) {
	v := newFakeVM(t)
	v.present["m"] = []vmSeries{
		seriesOf(map[string]string{"__name__": "m", "node": "n1"}, [2]float64{1000, 1}),
		seriesOf(map[string]string{"__name__": "m", "node": "n2"}, [2]float64{1000, 2}),
	}
	r := newTestReader(t, v)
	got, err := r.QueryRange("m", map[string]string{"node": "n2"}, 0, 2000, 1000)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(got) != 1 || got[0].Labels["node"] != "n2" {
		t.Fatalf("filtered = %+v, want only n2", got)
	}
}

type memStore struct {
	written   []tsdb.Sample
	retained  bool
	queryFail error
}

func (m *memStore) WriteBatch(samples []tsdb.Sample) error {
	m.written = append(m.written, samples...)
	return nil
}
func (m *memStore) QueryRange(string, map[string]string, int64, int64, int64) ([]tsdb.Series, error) {
	return nil, nil
}
func (m *memStore) QueryLatest(string, map[string]string, int64, ...int64) ([]tsdb.LatestPoint, error) {
	return nil, nil
}
func (m *memStore) Retain(context.Context, int64) error {
	m.retained = true
	return nil
}
func (m *memStore) Close() error { return nil }
