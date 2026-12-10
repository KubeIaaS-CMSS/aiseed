package uxstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/uxrecord"
)

func rejectionOf(id string, ts int64) uxrecord.Rejection {
	return uxrecord.Rejection{
		ID: id, ReceivedMS: ts, Path: "/v1/chat/completions",
		Stage: uxrecord.RejectionRouting, Code: "MODEL_NOT_FOUND", Status: http.StatusNotFound,
		APIKeyID: 3, UserID: 4, Source: uxrecord.SourceAPI,
	}
}

func rejectionWindow() (int64, int64) {
	return ms(day0) - time.Minute.Milliseconds(), ms(day0) + time.Minute.Milliseconds()
}

func TestRejectionRoundTripEveryField(t *testing.T) {
	s, _ := openTest(t, testOpts(newClock(day0)))
	want := rejectionOf("gw-full", ms(day0))
	s.ObserveRejection(want)
	mustSync(t, s, false)
	want.Weight = 1

	from, to := rejectionWindow()
	got, err := s.LookupRejections(context.Background(), LookupQuery{
		RequestID: want.ID, FromMS: from, ToMS: to,
	})
	if err != nil || len(got) != 1 {
		t.Fatalf("lookup = %+v, err = %v", got, err)
	}
	if !reflect.DeepEqual(got[0], want) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", got[0], want)
	}
	if st := s.Stats(); st.RejectionsObserved != 1 || st.RejectionsDropped != 0 ||
		st.RejectionRowsWritten != 1 || st.RejectionsSampledAway != 0 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestRejectionDetailSamplingKeepsCountsOfEveryWriterRecord(t *testing.T) {
	c := newClock(day0)
	opts := testOpts(c)
	opts.RejectionRowsPerSecond = 1
	s, _ := openTest(t, opts)
	for i, id := range []string{"first", "second", "third"} {
		s.ObserveRejection(rejectionOf(id, ms(day0)+int64(i)))
	}
	mustSync(t, s, false)

	type row struct {
		id     string
		weight int
	}
	var rows []row
	q, err := s.reader.Query(`SELECT id, weight FROM ` + rejPrefix + dayOf(ms(day0)) + ` ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	for q.Next() {
		var r row
		if err := q.Scan(&r.id, &r.weight); err != nil {
			q.Close()
			t.Fatal(err)
		}
		rows = append(rows, r)
	}
	q.Close()
	if fmt.Sprint(rows) != fmt.Sprint([]row{{"first", 1}, {"third", 2}}) {
		t.Fatalf("sampled rows = %+v", rows)
	}

	var total int
	if err := s.reader.QueryRow(`SELECT total FROM ` + rejCntPrefix + dayOf(ms(day0))).Scan(&total); err != nil || total != 3 {
		t.Fatalf("count = %d, err = %v, want 3", total, err)
	}
	if st := s.Stats(); st.RejectionsSampledAway != 1 || st.RejectionRowsWritten != 2 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestRejectionPartitionsAndRetentionDropTogether(t *testing.T) {
	c := newClock(day0)
	s, _ := openTest(t, testOpts(c))
	s.ObserveRejection(rejectionOf("old", ms(day0.AddDate(0, 0, -8))))
	s.ObserveRejection(rejectionOf("new", ms(day0)))
	mustSync(t, s, true)

	tables := tableNames(t, s)
	for _, name := range []string{rejPrefix + "20261004", rejCntPrefix + "20261004", rejPrefix + "20261012", rejCntPrefix + "20261012"} {
		if name == rejPrefix+"20261012" || name == rejCntPrefix+"20261012" {
			if !tables[name] {
				t.Errorf("missing table %s", name)
			}
			continue
		}
		if tables[name] {
			t.Errorf("%s survived retention", name)
		}
	}
	if got := strings.Join(dayTables(t, s), ","); got != "20261012" {
		t.Fatalf("days = %s", got)
	}
}

func TestOpenLazilyAddsRejectionTablesToAnOldFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ux.db")
	day := dayOf(ms(day0))
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range olderShapeDDL(day) {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = 2`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s := openAt(t, path, testOpts(newClock(day0)))
	tables := tableNames(t, s)
	for _, name := range []string{rejPrefix + day, rejCntPrefix + day} {
		if !tables[name] {
			t.Errorf("%s was not created on open", name)
		}
	}
	s.ObserveRejection(rejectionOf("after-open", ms(day0)))
	mustSync(t, s, false)
	if got := len(mustLookupRejections(t, s, "after-open")); got != 1 {
		t.Fatalf("stored %d rejections, want 1", got)
	}
}

func mustLookupRejections(t *testing.T, s *Store, id string) []uxrecord.Rejection {
	t.Helper()
	from, to := rejectionWindow()
	got, err := s.LookupRejections(context.Background(), LookupQuery{RequestID: id, FromMS: from, ToMS: to})
	if err != nil {
		t.Fatalf("lookup rejections: %v", err)
	}
	return got
}

func TestRejectionLookupQueryValidation(t *testing.T) {
	s, _ := openTest(t, testOpts(newClock(day0)))
	trace := traceOf(t, "4bf92f3577b34da6a3ce929d0e0e4736")
	from, to := rejectionWindow()
	for name, q := range map[string]LookupQuery{
		"trace id":        {TraceID: trace, FromMS: from, ToMS: to},
		"both ids":        {TraceID: trace, RequestID: "gw-1", FromMS: from, ToMS: to},
		"blank id":        {RequestID: " ", FromMS: from, ToMS: to},
		"no window":       {RequestID: "gw-1"},
		"reversed":        {RequestID: "gw-1", FromMS: to, ToMS: from},
		"window too wide": {RequestID: "gw-1", FromMS: from, ToMS: from + uxrecord.MaxLookupWindow.Milliseconds() + 1},
	} {
		if _, err := s.LookupRejections(context.Background(), q); !errors.Is(err, ErrBadQuery) {
			t.Errorf("%s: err = %v", name, err)
		}
	}

	s.ObserveRejection(rejectionOf("gw-1", ms(day0)))
	mustSync(t, s, false)
	day := dayOf(ms(day0))
	if _, err := s.writer.Exec(`UPDATE ` + rejPrefix + day + ` SET stage = 'later'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LookupRejections(context.Background(), LookupQuery{
		RequestID: "gw-1", FromMS: from, ToMS: to,
	}); !errors.Is(err, ErrBadQuery) {
		t.Fatalf("unknown stage: err = %v", err)
	}
}

// A refusal at any stage survives a request-id lookup. Admission is the
// newest stage, and lookup's stage table is a second copy of the enum: a
// stage missing from it turns every lookup of that refusal into an error.
func TestRejectionLookupAcceptsEveryStage(t *testing.T) {
	s, _ := openTest(t, testOpts(newClock(day0)))
	stages := []uxrecord.RejectionStage{
		uxrecord.RejectionAuthentication, uxrecord.RejectionPriority,
		uxrecord.RejectionRequestInput, uxrecord.RejectionRouting,
		uxrecord.RejectionAdmission,
	}
	for i, stage := range stages {
		r := rejectionOf(fmt.Sprintf("stage-%d", i), ms(day0)+int64(i))
		r.Stage = stage
		s.ObserveRejection(r)
	}
	mustSync(t, s, false)
	for i, stage := range stages {
		got := mustLookupRejections(t, s, fmt.Sprintf("stage-%d", i))
		if len(got) != 1 || got[0].Stage != stage {
			t.Errorf("stage %q: got %+v", stage, got)
		}
	}
}

func TestRequestAndRejectionStatisticsStayIndependent(t *testing.T) {
	s, _ := openTest(t, testOpts(newClock(day0)))
	s.Observe(okReq("request", 1, ms(day0)))
	s.ObserveRejection(rejectionOf("refusal", ms(day0)+1))
	mustSync(t, s, false)

	if got := len(allRequests(t, s, RequestQuery{DeploymentID: 1})); got != 1 {
		t.Fatalf("requests = %d, want 1", got)
	}
	if got := len(mustLookupRejections(t, s, "refusal")); got != 1 {
		t.Fatalf("rejections = %d, want 1", got)
	}
	cov, err := s.Coverage(context.Background(), 1, 0, 0)
	if err != nil || cov.Total != 1 {
		t.Fatalf("request coverage = %+v, err = %v", cov, err)
	}
	var total int
	if err := s.reader.QueryRow(`SELECT total FROM ` + rejCntPrefix + dayOf(ms(day0))).Scan(&total); err != nil || total != 1 {
		t.Fatalf("rejection count = %d, err = %v, want 1", total, err)
	}
}

func TestRejectionQueueFullDropsTheWholeRecord(t *testing.T) {
	c := newClock(day0)
	opts := testOpts(c)
	opts.Queue = 2
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	opts.beforeRecord = func() {
		once.Do(func() {
			close(entered)
			<-release
		})
	}
	s, path := openTest(t, opts)

	s.ObserveRejection(rejectionOf("held", ms(day0)))
	<-entered
	for i := range 9 {
		s.ObserveRejection(rejectionOf(fmt.Sprintf("q%d", i), ms(day0)+int64(i)+1))
	}
	close(release)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	st := s.Stats()
	if st.RejectionsObserved != 10 || st.RejectionsDropped != 7 || st.RejectionRowsWritten != 3 {
		t.Fatalf("stats = %+v", st)
	}

	s2 := openAt(t, path, testOpts(c))
	if got := len(mustLookupRejections(t, s2, "held")) + len(mustLookupRejections(t, s2, "q0")) +
		len(mustLookupRejections(t, s2, "q1")); got != 3 {
		t.Fatalf("stored %d rejection rows, want 3", got)
	}
	var total int
	if err := s2.reader.QueryRow(`SELECT total FROM ` + rejCntPrefix + dayOf(ms(day0))).Scan(&total); err != nil || total != 3 {
		t.Fatalf("count = %d, err = %v, want 3 (dropped rows are not counted)", total, err)
	}
}

func TestARejectionFlushFailureRollsBackItsRequest(t *testing.T) {
	c := newClock(day0)
	s, path := openTest(t, testOpts(c))
	s.Observe(okReq("ready", 1, ms(day0)))
	mustSync(t, s, false)
	day := dayOf(ms(day0))
	other, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.Exec(`CREATE TRIGGER reject_rejection BEFORE INSERT ON ` + rejPrefix + day +
		` BEGIN SELECT RAISE(ABORT, 'no rejection writes'); END`); err != nil {
		t.Fatal(err)
	}

	s.Observe(okReq("request", 1, ms(day0)+1))
	s.ObserveRejection(rejectionOf("refusal", ms(day0)+2))
	if err := s.sync(false); err == nil {
		t.Fatal("flush into the failing trigger succeeded")
	}
	if got := len(allRequests(t, s, RequestQuery{DeploymentID: 1})); got != 1 {
		t.Fatalf("requests after failed flush = %d, want only the earlier one", got)
	}
	if got := len(mustLookupRejections(t, s, "refusal")); got != 0 {
		t.Fatalf("rejections after failed flush = %d, want 0", got)
	}

	if _, err := other.Exec(`DROP TRIGGER reject_rejection`); err != nil {
		t.Fatal(err)
	}
	s.Observe(okReq("request", 1, ms(day0)+1))
	s.ObserveRejection(rejectionOf("refusal", ms(day0)+2))
	mustSync(t, s, false)
	if got := len(allRequests(t, s, RequestQuery{DeploymentID: 1})); got != 2 {
		t.Fatalf("requests after retry = %d, want 2", got)
	}
	if got := len(mustLookupRejections(t, s, "refusal")); got != 1 {
		t.Fatalf("rejections after retry = %d, want 1", got)
	}
}

func TestRejectionAfterCloseIsDroppedAndCounted(t *testing.T) {
	s, path := openTest(t, testOpts(newClock(day0)))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s.ObserveRejection(rejectionOf("late", ms(day0)))
	st := s.Stats()
	if st.RejectionsObserved != 1 || st.RejectionsDropped != 1 || st.RejectionRowsWritten != 0 {
		t.Fatalf("stats = %+v", st)
	}
	s2 := openAt(t, path, testOpts(newClock(day0)))
	if got := len(mustLookupRejections(t, s2, "late")); got != 0 {
		t.Fatalf("late rejection was written: %d", got)
	}
}
