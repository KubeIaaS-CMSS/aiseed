package tsdbvm

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/tsdb"
)

func init() {
	// The write-side tests exercise the retry loop; the production wait
	// would make them take seconds for nothing.
	writeBackoff = time.Millisecond
}

// TestWriteBatchRoundTrip pins the import path: written samples come back
// through export with the same read semantics as anything else in VM.
func TestWriteBatchRoundTrip(t *testing.T) {
	v := newFakeVM(t)
	s := newTestStore(t, v)
	at := time.Now().UnixMilli()
	samples := []tsdb.Sample{
		{Metric: "m", Labels: map[string]string{"node": "n1"}, Value: 1, TimeMS: at},
		{Metric: "m", Labels: map[string]string{"node": "n1"}, Value: 2, TimeMS: at + 1000},
	}
	if err := s.WriteBatch(samples); err != nil {
		t.Fatalf("write: %v", err)
	}
	series, err := s.QueryRange("m", map[string]string{"node": "n1"}, at-1, at+2000, 1000)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(series) != 1 || len(series[0].Points) != 2 || series[0].Points[1].Value != 2 {
		t.Fatalf("round trip = %+v", series)
	}
}

// TestRetryableAnswerIsRetried pins the policy: 503 then success delivers
// the batch and counts one retry.
func TestRetryableAnswerIsRetried(t *testing.T) {
	v := newFakeVM(t)
	v.failNext.Store(2) // the next two imports answer 503
	s := newTestStore(t, v)
	at := time.Now().UnixMilli()
	if err := s.WriteBatch([]tsdb.Sample{{Metric: "m", Labels: nil, Value: 1, TimeMS: at}}); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := s.WriteStats(); got.Forwarded != 1 || got.Retried != 2 || got.Dropped != 0 {
		t.Fatalf("stats = %+v", got)
	}
}

// TestFinalRefusalIsDroppedNotSpooled pins the classification: a 400 is
// permanent, so the batch is dropped and the spool stays empty.
func TestFinalRefusalIsDroppedNotSpooled(t *testing.T) {
	v := newFakeVM(t)
	v.failCode.Store(http.StatusBadRequest)
	s := New(Options{ReadPrivateHosts: func() []string { return []string{"127.0.0.1"} }, SpoolDir: filepath.Join(t.TempDir(), "spool")})
	if err := s.Configure(v.server.URL, nil); err != nil {
		t.Fatal(err)
	}
	err := s.WriteBatch([]tsdb.Sample{{Metric: "m", Value: 1, TimeMS: 1}})
	if err == nil {
		t.Fatal("a permanent refusal was not reported")
	}
	if got := s.WriteStats(); got.Dropped != 1 || got.Spooled != 0 {
		t.Fatalf("stats = %+v", got)
	}
}

// TestUnreachableVMSpoolsAndReplays pins the reliability model (ADR 0085
// decision 5): a batch for a dead VM is parked on disk, and pointing the
// store at a live VM replays it in the background.
func TestUnreachableVMSpoolsAndReplays(t *testing.T) {
	dead := newFakeVM(t)
	dead.server.Close() // connection refused from here on
	spoolDir := filepath.Join(t.TempDir(), "spool")
	s := New(Options{ReadPrivateHosts: func() []string { return []string{"127.0.0.1"} }, SpoolDir: spoolDir})
	if err := s.Configure(dead.server.URL, nil); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UnixMilli()
	if err := s.WriteBatch([]tsdb.Sample{{Metric: "m", Value: 7, TimeMS: at}}); err != nil {
		t.Fatalf("write to a dead VM: %v", err)
	}
	if got := s.WriteStats(); got.Spooled != 1 {
		t.Fatalf("stats = %+v, want the batch parked", got)
	}
	// A live VM and a retarget: the parked batch is replayed without a new
	// write having to arrive first.
	live := newFakeVM(t)
	if err := s.Configure(live.server.URL, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := s.WriteStats()
		if st.Replayed == 1 && st.SpoolFiles == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("spool never drained: %+v", st)
		}
		time.Sleep(10 * time.Millisecond)
	}
	series, err := s.QueryRange("m", nil, at-1, at+1000, 1000)
	if err != nil || len(series) != 1 || series[0].Points[0].Value != 7 {
		t.Fatalf("replayed data not readable: %+v, %v", series, err)
	}
}

// TestStopRetriesCancelsTheBackoff pins the shutdown contract: with retries
// cancelled, an undeliverable batch goes to the spool at once instead of
// holding the caller for the full backoff.
func TestStopRetriesCancelsTheBackoff(t *testing.T) {
	v := newFakeVM(t)
	v.failCode.Store(http.StatusServiceUnavailable)
	s := New(Options{ReadPrivateHosts: func() []string { return []string{"127.0.0.1"} }, SpoolDir: filepath.Join(t.TempDir(), "spool")})
	if err := s.Configure(v.server.URL, nil); err != nil {
		t.Fatal(err)
	}
	s.StopRetries()
	done := make(chan error, 1)
	go func() { done <- s.WriteBatch([]tsdb.Sample{{Metric: "m", Value: 1, TimeMS: 1}}) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("write: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("StopRetries did not cancel the retry backoff")
	}
	if got := s.WriteStats(); got.Spooled != 1 {
		t.Fatalf("stats = %+v, want the batch parked", got)
	}
}

// serveImport merges one gzipped JSON-line import batch into the fake's
// table, last write wins per timestamp, the way VM's import behaves.
func (v *fakeVM) serveImport(w http.ResponseWriter, body []byte) {
	if code := v.failCode.Load(); code != 0 {
		w.WriteHeader(int(code))
		return
	}
	if v.failNext.Add(-1) >= 0 {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	dec := json.NewDecoder(zr)
	v.mu.Lock()
	defer v.mu.Unlock()
	for {
		var line vmLine
		if err := dec.Decode(&line); err != nil {
			break
		}
		name := line.Metric["__name__"]
		byTS := map[int64]float64{}
		for _, s := range v.present[name] {
			if !sameLabels(s.Metric, line.Metric) {
				continue
			}
			for i, ts := range s.Timestamps {
				byTS[int64(ts)] = s.Values[i]
			}
		}
		for i, ts := range line.Timestamps {
			byTS[ts] = line.Values[i]
		}
		merged := vmSeries{Metric: line.Metric}
		for _, ts := range sortedKeys(byTS) {
			merged.Timestamps = append(merged.Timestamps, float64(ts))
			merged.Values = append(merged.Values, byTS[ts])
		}
		// Replace the series this line names, keep the others.
		kept := v.present[name][:0]
		for _, s := range v.present[name] {
			if !sameLabels(s.Metric, line.Metric) {
				kept = append(kept, s)
			}
		}
		v.present[name] = append(kept, merged)
	}
	w.WriteHeader(http.StatusNoContent)
}

func sameLabels(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func sortedKeys(m map[int64]float64) []int64 {
	keys := make([]int64, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}
