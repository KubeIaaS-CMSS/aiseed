package metricforward

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/tsdb"
)

// The fake VictoriaMetrics answers like vmsingle's /api/v1/import: POST
// only, application/json bodies (gzip when the request says so), one JSON
// line per sample with __name__ among the labels; 200 with an empty body,
// or what the test scripts.

type reply struct {
	status     int
	body       string
	retryAfter string
}

type fakeVM struct {
	t      *testing.T
	server *httptest.Server
	mu     sync.Mutex
	lines  []vmLine
	heads  []http.Header
	// script answers the calls in order; past its end every call gets 200.
	script []reply
	calls  int
	// hold, when set, blocks every call until it is closed.
	hold chan struct{}
}

func newVM(t *testing.T, script ...reply) *fakeVM {
	v := &fakeVM{t: t, script: script}
	v.server = httptest.NewServer(http.HandlerFunc(v.serve))
	t.Cleanup(v.server.Close)
	return v
}

func (v *fakeVM) serve(w http.ResponseWriter, r *http.Request) {
	if v.hold != nil {
		select {
		case <-v.hold:
		case <-r.Context().Done():
			return
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.calls++
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/api/v1/import") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.Header.Get("Content-Type") != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	// The script answers first: like a real VM, a refused import stores
	// nothing, so the lines are only recorded on accepting answers.
	if v.calls <= len(v.script) {
		s := v.script[v.calls-1]
		if s.retryAfter != "" {
			w.Header().Set("Retry-After", s.retryAfter)
		}
		w.WriteHeader(s.status)
		_, _ = w.Write([]byte(s.body))
		return
	}
	body := io.Reader(r.Body)
	if r.Header.Get("Content-Encoding") == "gzip" {
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body = zr
	}
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		var line vmLine
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			v.t.Errorf("fake VM: a line did not decode: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if line.Metric["__name__"] == "" {
			v.t.Errorf("fake VM: a line has no __name__: %s", sc.Text())
		}
		if len(line.Values) != len(line.Timestamps) {
			v.t.Errorf("fake VM: values and timestamps differ in length: %s", sc.Text())
		}
		v.lines = append(v.lines, line)
	}
	v.heads = append(v.heads, r.Header.Clone())
	w.WriteHeader(http.StatusOK)
}

func (v *fakeVM) count() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.lines)
}

func (v *fakeVM) headers() http.Header {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.heads) == 0 {
		return nil
	}
	return v.heads[0]
}

func fastOptions() Options {
	return Options{AllowPrivateHosts: []string{"127.0.0.1"}, BatchBatches: 3, FlushEvery: 20 * time.Millisecond, Backoff: 5 * time.Millisecond, MaxRetryAfter: 50 * time.Millisecond, CloseWait: time.Second}
}

func newForwarder(t *testing.T, v *fakeVM, opts Options) *Forwarder {
	t.Helper()
	f := New(opts)
	t.Cleanup(f.Close)
	if v != nil {
		if err := f.Configure(Config{Enabled: true, Endpoint: v.server.URL, Headers: map[string]string{"Authorization": "Bearer t0k"}}); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func batch(metric string, n int) []tsdb.Sample {
	out := make([]tsdb.Sample, n)
	for i := range out {
		out[i] = tsdb.Sample{Metric: metric, Labels: map[string]string{"node": "n1", "gpu": "0"}, Value: float64(i), TimeMS: 1760000000000 + int64(i)*10000}
	}
	return out
}

// Samples of the ingested batches travel to VM as JSON lines, one per
// sample, the metric name inside the metric map, with the configured
// headers, gzipped.
func TestBatchesTravelAsJSONLines(t *testing.T) {
	v := newVM(t)
	f := newForwarder(t, v, fastOptions())
	f.Observe(batch("aiseed_gpu_utilization", 2))
	f.Observe(batch("aiseed_node_mem_used_bytes", 3))
	waitFor(t, "five lines", func() bool { return v.count() == 5 })
	if st := f.Status(); st.Forwarded != 5 || st.Dropped != 0 || st.Failed != 0 {
		t.Fatalf("status = %+v", st)
	}
	h := v.headers()
	if h.Get("Authorization") != "Bearer t0k" {
		t.Fatal("the configured header did not travel")
	}
	if h.Get("Content-Encoding") != "gzip" {
		t.Fatal("the body was not gzipped")
	}
	v.mu.Lock()
	first := v.lines[0]
	v.mu.Unlock()
	if first.Metric["__name__"] != "aiseed_gpu_utilization" || first.Metric["node"] != "n1" || len(first.Values) != 1 || first.Timestamps[0] != 1760000000000 {
		t.Fatalf("first line = %+v", first)
	}
}

// A label value with characters JSON must escape, and an empty label set,
// both travel intact.
func TestEncodingEscapesAndEmptyLabels(t *testing.T) {
	v := newVM(t)
	f := newForwarder(t, v, fastOptions())
	f.Observe([]tsdb.Sample{{Metric: `aiseed_test"quote"`, Labels: map[string]string{"a": "line\nbreak"}, Value: -1.5, TimeMS: 1}})
	f.Observe([]tsdb.Sample{{Metric: "aiseed_bare", Value: 2, TimeMS: 2}})
	waitFor(t, "two lines", func() bool { return v.count() == 2 })
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.lines[0].Metric["__name__"] != `aiseed_test"quote"` || v.lines[0].Metric["a"] != "line\nbreak" || v.lines[0].Values[0] != -1.5 {
		t.Fatalf("escaped line = %+v", v.lines[0])
	}
	if len(v.lines[1].Metric) != 1 || v.lines[1].Metric["__name__"] != "aiseed_bare" || v.lines[1].Values[0] != 2 {
		t.Fatalf("bare line = %+v", v.lines[1])
	}
}

// A full queue drops whole batches without blocking Observe, and counts
// the samples lost.
func TestAFullQueueDropsAndCounts(t *testing.T) {
	v := newVM(t)
	v.hold = make(chan struct{})
	opts := fastOptions()
	opts.Queue, opts.BatchBatches = 2, 1
	f := newForwarder(t, v, opts)
	start := time.Now()
	for i := 0; i < 50; i++ {
		f.Observe(batch("aiseed_gpu_utilization", 2))
	}
	if took := time.Since(start); took > 100*time.Millisecond {
		t.Fatalf("Observe blocked for %v", took)
	}
	if st := f.Status(); st.Dropped < 40*2 {
		t.Fatalf("status = %+v", st)
	}
	close(v.hold)
}

// A disabled forwarder takes nothing; Configure switches at once; an
// invalid configuration is refused and the running one kept; turning
// forwarding off discards what was queued under it.
func TestConfigureSwitchesAtOnce(t *testing.T) {
	first, second := newVM(t), newVM(t)
	f := New(fastOptions())
	t.Cleanup(f.Close)
	f.Observe(batch("aiseed_a", 1))
	if first.count()+second.count() != 0 {
		t.Fatal("a disabled forwarder sent")
	}
	if err := f.Configure(Config{Enabled: true, Endpoint: "not a url"}); err == nil {
		t.Fatal("an invalid configuration was taken")
	}
	if err := f.Configure(Config{Enabled: true, Endpoint: first.server.URL}); err != nil {
		t.Fatal(err)
	}
	f.Observe(batch("aiseed_a", 1))
	waitFor(t, "first", func() bool { return first.count() == 1 })
	if err := f.Configure(Config{Enabled: true, Endpoint: second.server.URL + "/api/v1/import"}); err != nil {
		t.Fatal(err)
	}
	f.Observe(batch("aiseed_b", 1))
	waitFor(t, "second", func() bool { return second.count() == 1 })
	if first.count() != 1 {
		t.Fatal("the old endpoint got more")
	}

	second.hold = make(chan struct{})
	opts := fastOptions()
	opts.FlushEvery = time.Hour
	off := newForwarder(t, second, opts)
	off.Observe(batch("aiseed_c", 1))
	if err := off.Configure(Config{}); err != nil {
		t.Fatal(err)
	}
	off.Close()
	close(second.hold)
	// The one line second holds is from the earlier "to-second" batch; the
	// batch queued under the old configuration was discarded, not sent.
	if st := off.Status(); st.Enabled || st.Forwarded != 0 || second.count() != 1 {
		t.Fatalf("status %+v lines %d", st, second.count())
	}
}

// 503 with a Retry-After is retried and then accepted; the retry backs off.
func TestRetryableAnswersAreRetried(t *testing.T) {
	v := newVM(t, reply{status: http.StatusServiceUnavailable, body: "busy", retryAfter: "1"})
	f := newForwarder(t, v, fastOptions())
	f.Observe(batch("aiseed_a", 1))
	waitFor(t, "the retried line", func() bool { return f.Status().Forwarded == 1 })
	if st := f.Status(); st.Failed != 0 || st.LastError != "" {
		t.Fatalf("status = %+v", st)
	}
	v.mu.Lock()
	calls := v.calls
	v.mu.Unlock()
	if calls < 2 {
		t.Fatalf("no retry happened: %d calls", calls)
	}
}

// A final answer is not retried: the batch is failed and the error kept.
func TestFinalAnswersAreNotRetried(t *testing.T) {
	v := newVM(t, reply{status: http.StatusBadRequest, body: `{"status":"error"}`})
	f := newForwarder(t, v, fastOptions())
	f.Observe(batch("aiseed_a", 2))
	waitFor(t, "the failure", func() bool { return f.Status().Failed == 2 })
	v.mu.Lock()
	calls := v.calls
	v.mu.Unlock()
	if calls != 1 {
		t.Fatalf("a final answer was retried: %d calls", calls)
	}
	if st := f.Status(); !strings.Contains(st.LastError, "400") {
		t.Fatalf("last error = %q", st.LastError)
	}
}

// An unreachable VM exhausts its retries and fails the batch.
func TestAnUnreachableVMFails(t *testing.T) {
	v := newVM(t)
	url := v.server.URL
	v.server.Close()
	f := newForwarder(t, nil, fastOptions())
	if err := f.Configure(Config{Enabled: true, Endpoint: url}); err != nil {
		t.Fatal(err)
	}
	f.Observe(batch("aiseed_a", 1))
	waitFor(t, "the failure", func() bool { return f.Status().Failed == 1 })
	if st := f.Status(); st.Forwarded != 0 {
		t.Fatalf("status = %+v", st)
	}
}

// Close sends what is queued; with a VM that hangs it gives up after
// CloseWait and counts the rest.
func TestCloseDrainsWithinItsDeadline(t *testing.T) {
	v := newVM(t)
	opts := fastOptions()
	opts.FlushEvery = time.Hour
	f := newForwarder(t, v, opts)
	f.Observe(batch("aiseed_a", 2))
	f.Observe(batch("aiseed_b", 3))
	f.Close()
	if v.count() != 5 || f.Status().Forwarded != 5 {
		t.Fatalf("lines %d status %+v", v.count(), f.Status())
	}
	f.Observe(batch("aiseed_late", 1))
	if f.Status().Dropped != 1 {
		t.Fatalf("a batch after Close: %+v", f.Status())
	}

	hung := newVM(t)
	hung.hold = make(chan struct{})
	defer close(hung.hold)
	opts.CloseWait = 100 * time.Millisecond
	slow := newForwarder(t, hung, opts)
	slow.Observe(batch("aiseed_a", 1))
	start := time.Now()
	slow.Close()
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("Close took %v", took)
	}
	if st := slow.Status(); st.Forwarded != 0 || st.Failed+st.Dropped != 1 {
		t.Fatalf("status = %+v", st)
	}
}

// Test posts one line to a configuration that need not be the running one,
// says what VM answered and leaves the counters alone.
func TestTestSendsOneLine(t *testing.T) {
	v := newVM(t)
	f := newForwarder(t, nil, fastOptions())
	res, err := f.Test(t.Context(), Config{Endpoint: v.server.URL, Headers: map[string]string{"X-Scope-OrgID": "lab"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(res.URL, "/api/v1/import") {
		t.Fatalf("url = %s", res.URL)
	}
	if v.count() != 1 {
		t.Fatalf("lines %d", v.count())
	}
	if h := v.headers(); h.Get("X-Scope-OrgID") != "lab" {
		t.Fatal("the test header did not travel")
	}
	if st := f.Status(); st.Forwarded != 0 || st.Failed != 0 || st.Dropped != 0 {
		t.Fatalf("Test touched the counters: %+v", st)
	}
}

// ImportURL takes a base address or a full import path, and refuses what
// is not a plain http(s) URL.
func TestImportURLAndValidate(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"http://vm:8428", "http://vm:8428/api/v1/import"},
		{"http://vm:8428/", "http://vm:8428/api/v1/import"},
		{"http://vm:8428/api/v1/import", "http://vm:8428/api/v1/import"},
		{"https://vm.example", "https://vm.example/api/v1/import"},
	} {
		got, err := ImportURL(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ImportURL(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "vm:8428", "ftp://vm", "http://vm?a=b", "http://user:pass@vm"} {
		if _, err := ImportURL(bad); err == nil {
			t.Errorf("ImportURL(%q) was accepted", bad)
		}
	}
	if err := (Config{Enabled: true, Endpoint: "http://vm:8428"}).Validate(); err != nil {
		t.Errorf("a valid configuration was refused: %v", err)
	}
	if err := (Config{Headers: map[string]string{"Content-Type": "x"}}).Validate(); err == nil {
		t.Error("a reserved header was accepted")
	}
	if err := (Config{Headers: map[string]string{"X-A": "line\nbreak"}}).Validate(); err == nil {
		t.Error("a header with a line break was accepted")
	}
}

// Samples renders the forwarder's counters as exposition samples, the
// three cumulative totals and the queue gauge.
func TestSamplesRendersTheCounters(t *testing.T) {
	v := newVM(t)
	f := newForwarder(t, v, fastOptions())
	f.Observe(batch("aiseed_a", 2))
	waitFor(t, "the lines", func() bool { return v.count() == 2 })
	for _, s := range f.Samples()() {
		if !strings.HasPrefix(s.Metric, "aiseed_metricforward_") {
			t.Errorf("metric = %s", s.Metric)
		}
		if s.Labels["node"] != "server" {
			t.Errorf("labels = %v", s.Labels)
		}
	}
}
