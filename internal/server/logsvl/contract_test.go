//go:build docker

package logsvl

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/logstore"
)

// The contract tests run against a real VictoriaLogs container (the docker
// build tag, the same convention tsdbvm's VM tests use): they prove the
// reader answers logstore.Store queries with the semantics the SQLite
// implementation has, so the shadow form can diff the two on live traffic.
//
// Run: docker run -d --name vlogs-ctest -p 9428:9428 victoriametrics/victoria-logs:latest
//      AISEED_TEST_VLOGS=http://127.0.0.1:9428 go test -tags docker ./internal/server/logsvl/

const testEndpointEnv = "AISEED_TEST_VLOGS"

func testReader(t *testing.T) *Reader {
	t.Helper()
	ep := os.Getenv(testEndpointEnv)
	if ep == "" {
		t.Skipf("set %s to a VictoriaLogs endpoint to run this test", testEndpointEnv)
	}
	r := New(Options{
		Timeout: 10 * time.Second,
		// The contract test targets a loopback container; the production
		// reader takes no allow list and refuses private hosts by default.
		ReadPrivateHosts: func() []string { return []string{"127.0.0.1", "localhost"} },
	})
	if err := r.Configure(ep, nil); err != nil {
		t.Fatalf("configure: %v", err)
	}
	return r
}

// seed writes a fixed corpus through the insert endpoint and waits for it
// to be queryable. Fields are flat (instance/node/level/source), the shape
// the ingest mirror writes (ADR 0086).
func seed(t *testing.T, r *Reader, entries []logstore.Entry) {
	t.Helper()
	endpoint := r.currentEndpoint()
	var sb strings.Builder
	for _, e := range entries {
		sb.WriteString(fmt.Sprintf(`{"_msg":%s,"_time":"%s","instance":%s,"node":%s,"level":%s,"source":%s}%s`,
			jsonStr(e.Line),
			time.UnixMilli(e.TimeMS).UTC().Format(time.RFC3339Nano),
			jsonStr(e.Instance), jsonStr(e.Node), jsonStr(e.Level), jsonStr(e.Source),
			"\n"))
	}
	resp, err := http.Post(endpoint+"/insert/jsonline", "application/stream+json", strings.NewReader(sb.String()))
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("insert: HTTP %d", resp.StatusCode)
	}
	// Give the store a moment to make the batch queryable.
	time.Sleep(1 * time.Second)
}

func (r *Reader) currentEndpoint() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.endpoint
}

func jsonStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestContractSearchPhrase(t *testing.T) {
	r := testReader(t)
	base := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Hour)
	seed(t, r, []logstore.Entry{
		{TimeMS: base.Add(1 * time.Second).UnixMilli(), Instance: "ctr-1", Node: "n1", Level: "error", Source: "instance", Line: "torch.cuda.OutOfMemoryError: CUDA out of memory"},
		{TimeMS: base.Add(2 * time.Second).UnixMilli(), Instance: "ctr-1", Node: "n1", Level: "info", Source: "instance", Line: "server started"},
	})
	// The corpus is unique per run through the timestamp: re-running the
	// suite against the same container must not double-count, so the page
	// read is bounded to this run's window.
	res, err := r.Search(logstore.Filter{Query: `"out of memory"`, FromMS: base.Add(-time.Minute).UnixMilli(), Limit: 10})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(res.Entries) != 1 {
		t.Fatalf("phrase match: got %d entries, want 1", len(res.Entries))
	}
	if !strings.Contains(res.Entries[0].Line, "OutOfMemoryError") {
		t.Errorf("phrase matched wrong row: %q", res.Entries[0].Line)
	}
}

func TestContractLevelAtOrAbove(t *testing.T) {
	r := testReader(t)
	base := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Hour)
	seed(t, r, []logstore.Entry{
		{TimeMS: base.Add(10 * time.Second).UnixMilli(), Instance: "ctr-2", Level: "debug", Source: "instance", Line: "dbg one"},
		{TimeMS: base.Add(11 * time.Second).UnixMilli(), Instance: "ctr-2", Level: "info", Source: "instance", Line: "inf one"},
		{TimeMS: base.Add(12 * time.Second).UnixMilli(), Instance: "ctr-2", Level: "warn", Source: "instance", Line: "wrn one"},
		{TimeMS: base.Add(13 * time.Second).UnixMilli(), Instance: "ctr-2", Level: "error", Source: "instance", Line: "err one"},
	})
	res, err := r.Search(logstore.Filter{Level: "warn", FromMS: base.Add(9 * time.Second).UnixMilli(), ToMS: base.Add(2 * time.Minute).UnixMilli(), Limit: 10})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(res.Entries) != 2 { // warn + error, not debug/info
		t.Fatalf("level >= warn: got %d entries, want 2", len(res.Entries))
	}
	for _, e := range res.Entries {
		if e.Level != "warn" && e.Level != "error" {
			t.Errorf("level filter leaked %q", e.Level)
		}
	}
}

func TestContractInclusiveEnd(t *testing.T) {
	r := testReader(t)
	base := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Hour)
	atBoundary := base.Add(20 * time.Second).UnixMilli()
	seed(t, r, []logstore.Entry{
		{TimeMS: atBoundary, Instance: "ctr-3", Level: "info", Source: "instance", Line: "boundary row"},
	})
	// ToMS is inclusive: a row exactly at ToMS must be returned (the +1ms
	// end translation exists for this row).
	res, err := r.Search(logstore.Filter{FromMS: atBoundary, ToMS: atBoundary, Limit: 10})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(res.Entries) != 1 {
		t.Fatalf("inclusive end: got %d entries, want 1", len(res.Entries))
	}
}

func TestContractHistogram(t *testing.T) {
	r := testReader(t)
	base := time.Now().UTC().Truncate(time.Minute).Add(-30 * time.Minute)
	var entries []logstore.Entry
	for i := 0; i < 3; i++ {
		entries = append(entries, logstore.Entry{TimeMS: base.Add(time.Duration(i) * time.Minute).UnixMilli(), Instance: "ctr-4", Level: "error", Source: "instance", Line: fmt.Sprintf("e%d", i)})
	}
	entries = append(entries, logstore.Entry{TimeMS: base.Add(time.Second).UnixMilli(), Instance: "ctr-4", Level: "info", Source: "instance", Line: "i0"})
	seed(t, r, entries)
	buckets, err := r.Histogram(logstore.Filter{FromMS: base.Add(-time.Second).UnixMilli(), ToMS: base.Add(4 * time.Minute).UnixMilli()}, 60_000)
	if err != nil {
		t.Fatalf("histogram: %v", err)
	}
	var total int64
	for _, b := range buckets {
		for _, n := range b.Counts {
			total += n
		}
	}
	if total != 4 {
		t.Fatalf("histogram total: got %d, want 4", total)
	}
}

// TestContractAppendWritesAndReadsBack proves the one-store contract end to
// end: what Append stores is what Search returns, with the flat-field
// mapping intact and special characters surviving the JSON round trip.
func TestContractAppendWritesAndReadsBack(t *testing.T) {
	r := testReader(t)
	base := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Hour)
	want := logstore.Entry{
		TimeMS:   base.Add(40 * time.Second).UnixMilli(),
		Instance: "ctr-6",
		Node:     "n6",
		Level:    "error",
		Source:   "instance",
		Line:     `quotes "inside" and \ backslash`,
	}
	if err := r.Append([]logstore.Entry{want}); err != nil {
		t.Fatalf("append: %v", err)
	}
	// VictoriaLogs makes an inserted batch queryable within a moment, but
	// the exact delay is an implementation detail: poll for the row up to
	// 5s instead of guessing one fixed sleep.
	var res logstore.Result
	var err error
	deadline := time.Now().Add(5 * time.Second)
	for {
		res, err = r.Search(logstore.Filter{Instance: "ctr-6", FromMS: base.Add(-time.Minute).UnixMilli(), ToMS: base.Add(2 * time.Minute).UnixMilli(), Limit: 10})
		if err != nil {
			t.Fatalf("search back: %v", err)
		}
		if len(res.Entries) > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("search back: %v", err)
	}
	if len(res.Entries) != 1 {
		t.Fatalf("read back: got %d entries, want 1", len(res.Entries))
	}
	got := res.Entries[0]
	if got.Line != want.Line || got.Level != want.Level || got.Node != want.Node || got.TimeMS != want.TimeMS {
		t.Errorf("round trip mismatch:\n got %+v\nwant %+v", got, want)
	}
}

func TestContractTailOldestFirst(t *testing.T) {
	r := testReader(t)
	base := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Hour)
	seed(t, r, []logstore.Entry{
		{TimeMS: base.Add(30 * time.Second).UnixMilli(), Instance: "ctr-5", Level: "info", Source: "instance", Line: "second"},
		{TimeMS: base.Add(31 * time.Second).UnixMilli(), Instance: "ctr-5", Level: "info", Source: "instance", Line: "first"},
	})
	entries, err := r.Tail("ctr-5", 10)
	if err != nil {
		t.Fatalf("tail: %v", err)
	}
	// Tail answers across the instance's whole history; a shared container
	// may carry rows from earlier runs. Keep only this run's window and the
	// newest two rows of it — the seeded pair, newest last.
	var inWindow []logstore.Entry
	for _, e := range entries {
		if e.TimeMS >= base.Add(-time.Minute).UnixMilli() {
			inWindow = append(inWindow, e)
		}
	}
	if len(inWindow) < 2 {
		t.Fatalf("tail: got %d in window, want >= 2", len(inWindow))
	}
	tail := inWindow[len(inWindow)-2:]
	// Oldest-first: "second" (30s) precedes "first" (31s).
	if tail[0].Line != "second" || tail[1].Line != "first" {
		t.Errorf("tail order: got [%q, %q], want [second, first]", tail[0].Line, tail[1].Line)
	}
}

// TestContractContextTwoPhase proves the two-phase context window: on a
// chatty source whose ±1min span holds far more rows than the window asks
// for, the anchor must still come back with its own neighbours (a single
// desc query over the span would return the span's newest rows and miss the
// anchor entirely), and a source-scoped window must not leak rows of
// another scope (ADR 0086: selflog rows carry no instance/node, the window
// is scoped by source).
func TestContractContextTwoPhase(t *testing.T) {
	r := testReader(t)
	base := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	entries := make([]logstore.Entry, 0, 101)
	// 100 server rows 100ms apart: the span holds ~6x more rows than the
	// 2/2 window requests, so the limits cannot be satisfied by the whole
	// span being small.
	for i := 0; i < 100; i++ {
		entries = append(entries, logstore.Entry{
			Source: logstore.SourceServer, Level: "info",
			TimeMS: base.Add(time.Duration(i) * 100 * time.Millisecond).UnixMilli(),
			Line:   fmt.Sprintf("ctx-two-phase row %d", i),
		})
	}
	// Another source inside the span: must stay out of a source-scoped window.
	entries = append(entries, logstore.Entry{
		Source: logstore.SourceAgent, TimeMS: base.Add(5 * time.Second).UnixMilli(), Line: "ctx-two-phase agent noise",
	})
	seed(t, r, entries)

	anchor := entries[50]
	rows, idx, err := r.Context("", "", logstore.SourceServer, anchor.TimeMS, 0, 2, 2)
	if err != nil {
		t.Fatalf("context: %v", err)
	}
	if idx != 2 {
		t.Fatalf("matchIndex = %d for a 2/2 window; want 2", idx)
	}
	if len(rows) != 5 {
		t.Fatalf("window = %d rows, want 5", len(rows))
	}
	want := []string{"ctx-two-phase row 48", "ctx-two-phase row 49", "ctx-two-phase row 50", "ctx-two-phase row 51", "ctx-two-phase row 52"}
	for i, w := range want {
		if rows[i].Line != w {
			t.Errorf("rows[%d] = %q, want %q", i, rows[i].Line, w)
		}
		if rows[i].Source != logstore.SourceServer {
			t.Errorf("rows[%d] leaked another source: %+v", i, rows[i])
		}
	}
}
