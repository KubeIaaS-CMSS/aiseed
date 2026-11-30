package statsdb

import (
	"context"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/rollup"
)

func TestKeyQualityAddRollReadAndRetain(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	loc := time.UTC

	var q rollup.Quality
	q.Requests, q.Completed, q.Error = 10, 9, 1
	for i := 0; i < 9; i++ {
		q.TTFT.Observe(300)
		q.EndToEnd.Observe(5000)
	}
	k1 := rollup.KeyQualityKey{HourMS: hourMS(21, 16), APIKeyID: 3}
	k2 := rollup.KeyQualityKey{HourMS: hourMS(21, 17), APIKeyID: 3}
	kOther := rollup.KeyQualityKey{HourMS: hourMS(21, 16), APIKeyID: 4}
	for _, k := range []rollup.KeyQualityKey{k1, k2, kOther} {
		if err := s.AddKeyQuality(ctx, map[rollup.KeyQualityKey]rollup.Quality{k: q}); err != nil {
			t.Fatal(err)
		}
	}
	// A second add to the same row merges, not replaces.
	if err := s.AddKeyQuality(ctx, map[rollup.KeyQualityKey]rollup.Quality{k1: q}); err != nil {
		t.Fatal(err)
	}

	day := rollup.Day(20261021)
	if err := s.RollupDay(ctx, day, loc); err != nil {
		t.Fatal(err)
	}
	if rolled, err := s.RolledDay(ctx, day); err != nil || !rolled {
		t.Fatalf("day rolled = %v, %v", rolled, err)
	}

	rows, err := s.KeyQualityDays(ctx, day, day.Next())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("day rows = %d, want 2 keys", len(rows))
	}
	var sum rollup.Quality
	for _, r := range rows {
		sum.Add(r.Quality)
		if r.APIKeyID == 3 && (r.Requests != 30 || r.TTFT.Count() != 27) {
			t.Fatalf("key 3 = requests %d ttft %d", r.Requests, r.TTFT.Count())
		}
	}
	if sum.Requests != 40 || sum.TTFT.Count() != 36 {
		t.Fatalf("sum = requests %d ttft %d", sum.Requests, sum.TTFT.Count())
	}
	// Re-rolling replaces the day rows rather than doubling them.
	if err := s.RollupDay(ctx, day, loc); err != nil {
		t.Fatal(err)
	}
	rows, err = s.KeyQualityDays(ctx, day, day.Next())
	if err != nil {
		t.Fatal(err)
	}
	sum = rollup.Quality{}
	for _, r := range rows {
		sum.Add(r.Quality)
	}
	if sum.Requests != 40 {
		t.Fatalf("after re-roll requests = %d", sum.Requests)
	}

	// Hours are read separately, for days not rolled up or the open day.
	hours, err := s.KeyQualityHours(ctx, hourMS(21, 16), hourMS(22, 0))
	if err != nil {
		t.Fatal(err)
	}
	sum = rollup.Quality{}
	for _, r := range hours {
		sum.Add(r.Quality)
	}
	if sum.Requests != 40 {
		t.Fatalf("hours requests = %d", sum.Requests)
	}

	// Retention removes both tables.
	n, err := s.Retain(ctx, hourMS(22, 0), rollup.Day(20261022))
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("retain removed nothing")
	}
	rows, err = s.KeyQualityDays(ctx, day, day.Next())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("after retain day rows = %d", len(rows))
	}
	hours, err = s.KeyQualityHours(ctx, hourMS(21, 0), hourMS(22, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(hours) != 0 {
		t.Fatalf("after retain hour rows = %d", len(hours))
	}
}
