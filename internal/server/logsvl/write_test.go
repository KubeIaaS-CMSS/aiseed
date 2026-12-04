package logsvl

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/logstore"
)

func init() {
	// Compress the retry/replay waits; production timings would make these
	// tests take minutes (the same knob tsdbvm's write tests expose).
	writeBackoff = time.Millisecond
	replayEvery = 50 * time.Millisecond
}

// A flaky server answers 503 while down is true, and 200 otherwise, counting
// accepted bodies — the fixture the spool's park/replay cycle needs.
type flakyVL struct {
	mu  atomic.Bool
	got atomic.Uint64
	srv *httptest.Server
}

func newFlakyVL(t *testing.T) *flakyVL {
	t.Helper()
	f := &flakyVL{}
	mux := http.NewServeMux()
	mux.HandleFunc("/insert/jsonline", func(w http.ResponseWriter, r *http.Request) {
		if f.mu.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		f.got.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *flakyVL) down() { f.mu.Store(true) }
func (f *flakyVL) up()   { f.mu.Store(false) }

// TestAppendSpoolsWhileDownAndReplays verifies the reliability model end to
// end (ADR 0086, mirroring tsdbvm's): with VL down, Append parks the batch
// and returns nil (ingest is not blocked); once VL answers, the replay loop
// delivers the parked bytes.
func TestAppendSpoolsWhileDownAndReplays(t *testing.T) {
	f := newFlakyVL(t)
	dir := t.TempDir()
	r := NewWithSpool(Options{ReadPrivateHosts: func() []string { return []string{"127.0.0.1"} }}, dir, 1<<20)
	if err := r.Configure(f.srv.URL, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })

	f.down()
	entries := []logstore.Entry{{TimeMS: time.Now().UnixMilli(), Instance: "ctr-s", Level: "error", Source: "instance", Line: "spool me"}}
	if err := r.Append(entries); err != nil {
		t.Fatalf("Append while down must park, not fail: %v", err)
	}
	st := r.WriteStats()
	if st.Spooled != 1 || st.SpoolFiles != 1 {
		t.Fatalf("expected 1 spooled row in 1 file, got %+v", st)
	}
	if got := f.got.Load(); got != 0 {
		t.Fatalf("nothing can be delivered while down; got %d accepts", got)
	}

	f.up()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if f.got.Load() >= 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := f.got.Load(); got < 1 {
		t.Fatalf("replay did not deliver the parked batch; accepts=%d", got)
	}
	// The stats show the replay and an empty spool.
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st = r.WriteStats()
		if st.Replayed >= 1 && st.SpoolFiles == 0 && !st.Degraded {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	st = r.WriteStats()
	if st.Replayed < 1 || st.SpoolFiles != 0 || st.Degraded {
		t.Fatalf("replay stats wrong: %+v", st)
	}
	// f.got counts only /insert/jsonline requests (that is the sole mux
	// route), so the replay above already pins both the delivery and the
	// endpoint path. Write-then-read against a real VL is covered by the
	// contract test; an httptest server stores nothing and cannot answer a
	// search here.
}

// TestSpoolFullDropsAndCounts pins the last resort: a full spool drops the
// batch and the counters say so.
func TestSpoolFullDropsAndCounts(t *testing.T) {
	f := newFlakyVL(t)
	f.down()
	dir := t.TempDir()
	r := NewWithSpool(Options{ReadPrivateHosts: func() []string { return []string{"127.0.0.1"} }}, dir, 1) // 1 byte: everything overflows
	if err := r.Configure(f.srv.URL, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	entries := []logstore.Entry{{TimeMS: time.Now().UnixMilli(), Level: "error", Source: "instance", Line: "x"}}
	if err := r.Append(entries); err == nil {
		t.Fatal("a full spool must surface an error")
	}
	st := r.WriteStats()
	if st.SpoolDropped != 1 || st.Dropped != 1 {
		t.Fatalf("drop not counted: %+v", st)
	}
}

// TestSpoolSurvivesRestart proves the on-disk parking is real: files written
// by one reader are replayed by a fresh reader over the same directory.
func TestSpoolSurvivesRestart(t *testing.T) {
	f := newFlakyVL(t)
	f.down()
	dir := t.TempDir()
	r1 := NewWithSpool(Options{ReadPrivateHosts: func() []string { return []string{"127.0.0.1"} }}, dir, 1<<20)
	if err := r1.Configure(f.srv.URL, nil); err != nil {
		t.Fatal(err)
	}
	if err := r1.Append([]logstore.Entry{{TimeMS: time.Now().UnixMilli(), Level: "warn", Source: "instance", Line: "parked across restart"}}); err != nil {
		t.Fatalf("park: %v", err)
	}
	// Close without an up window: the payload stays on disk.
	r1.Close()
	files, err := os.ReadDir(dir)
	if err != nil || len(files) == 0 {
		t.Fatalf("expected a parked file on disk, err=%v n=%d", err, len(files))
	}

	f.up()
	r2 := NewWithSpool(Options{ReadPrivateHosts: func() []string { return []string{"127.0.0.1"} }}, dir, 1<<20)
	if err := r2.Configure(f.srv.URL, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r2.Close() })
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if f.got.Load() >= 1 {
			return // replayed after restart
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("restart did not replay the parked file; accepts=%d", f.got.Load())
	_ = filepath.Join // keep import if asserts above change
}
