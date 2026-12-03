package tsdb

// Contract is the tsdb.Store semantic contract, expressed once for every
// implementation (ADR 0085 decision 4): the SQLite store and the
// VictoriaMetrics adapter both run ContractCases, so "the mirror answers
// what the monitor reads" is a tested property rather than an assumption.
//
// The cases cover what the read path depends on and what differs between
// storage engines: bucketing that keeps the last value, empty results that
// marshal as [] rather than null, and QueryLatest's newest-in-window rule.
// They deliberately avoid anything engine-specific (Retain, schema columns,
// SQL plans).
//
// Every case is expressed relative to a Base timestamp rather than at
// absolute epoch milliseconds. That is not cosmetic: a real VictoriaMetrics
// drops samples far outside its retention (an epoch-1000 sample never becomes
// queryable at all), so an absolute-time contract can only be verified
// against embedded stores. Callers pass Base = 0 for an embedded store and a
// recent instant for a real one; the assertions are identical either way.
//
// Deliberately NOT in the contract — and documented here so its absence is a
// decision rather than an oversight:
//
//   - A series that matches the filter but has no samples in the window
//     answering as an entry with empty Points. The SQLite schema makes this
//     a free by-product of its series/samples split (a LEFT JOIN row), but
//     VictoriaMetrics' export answers only series that HAVE samples in the
//     window. The monitor read path never distinguishes the two: every
//     caller tests `len(series) == 0 || len(series[0].Points) == 0` and
//     treats both as "no data" (internal/server/monitor/window*.go), so
//     synthesising the empty entry from /api/v1/series would buy a second
//     round trip for an answer nobody reads.
//   - Retain: a reader has no data-lifecycle responsibility (ADR 0085
//     decision 3 keeps the adapter's Retain a no-op; retention is the VM
//     deployment's -retentionPeriod).

import (
	"encoding/json"
	"sort"
	"testing"
)

// ContractCase is one behaviour every Store must show. Setup receives a
// store already open and empty. Times are offsets from Base, applied by the
// runner before Samples are written and passed to Run for its queries.
type ContractCase struct {
	Name string
	// Samples are written before the queries run; their TimeMS are absolute
	// (built with at(base, offset) by the case's own constructor).
	Samples []Sample
	// Run asserts the case against s and fails with t. base is the run's
	// time origin, so query windows and expected timestamps are expressed
	// relative to it.
	Run func(t *testing.T, s Store, base int64, logf func(format string, args ...any))
}

// at is a timestamp at offset from base: the only way cases name times.
func at(base, offset int64) int64 { return base + offset }

// contractMetric is the metric name every case uses.
const contractMetric = "aiseed_contract_metric"

// contractSample builds a sample of contractMetric at base+offset; gpu
// selects the series and node is a constant second label.
func contractSample(base, offset int64, gpu string, v float64) Sample {
	return Sample{
		Metric: contractMetric,
		Labels: map[string]string{"gpu": gpu, "node": "node-1"},
		Value:  v,
		TimeMS: at(base, offset),
	}
}

// ContractCases returns the shared list. The samples' timestamps are built
// from base here so the same case body serves every implementation.
func ContractCases(base int64) []ContractCase {
	return []ContractCase{
		{
			Name: "range selects by exact label matcher",
			Samples: []Sample{
				contractSample(base, 1000, "0", 10),
				contractSample(base, 1000, "1", 90),
				contractSample(base, 2000, "0", 20),
				contractSample(base, 2000, "1", 80),
				contractSample(base, 3000, "0", 30),
				contractSample(base, 3000, "1", 70),
			},
			Run: func(t *testing.T, s Store, base int64, logf func(string, ...any)) {
				one, err := s.QueryRange(contractMetric, map[string]string{"gpu": "0"}, base, at(base, 10_000), 1000)
				if err != nil {
					t.Fatalf("query one: %v", err)
				}
				if len(one) != 1 {
					t.Fatalf("series = %d, want 1: %+v", len(one), one)
				}
				if one[0].Labels["gpu"] != "0" || one[0].Labels["node"] != "node-1" {
					t.Fatalf("labels = %v, want gpu=0 node=node-1", one[0].Labels)
				}
				assertValues(t, one[0].Points, []float64{10, 20, 30})

				all, err := s.QueryRange(contractMetric, nil, base, at(base, 10_000), 1000)
				if err != nil {
					t.Fatalf("query all: %v", err)
				}
				if len(all) != 2 {
					t.Fatalf("series = %d, want 2: %+v", len(all), all)
				}
			},
		},
		{
			Name:    "empty result is a non-nil empty slice that marshals as []",
			Samples: nil,
			Run: func(t *testing.T, s Store, base int64, logf func(string, ...any)) {
				got, err := s.QueryRange("no_such_metric", nil, base, at(base, 10_000), 1000)
				if err != nil {
					t.Fatalf("query: %v", err)
				}
				if got == nil {
					t.Fatal("nil slice for an empty result; want non-nil empty")
				}
				b, err := json.Marshal(got)
				if err != nil {
					t.Fatal(err)
				}
				if string(b) != "[]" {
					t.Fatalf("json = %s, want []", b)
				}
			},
		},
		{
			Name: "bucketing keeps the last value per step",
			Samples: []Sample{
				contractSample(base, 1000, "0", 1),
				contractSample(base, 5000, "0", 2),
				contractSample(base, 9000, "0", 3), // last in bucket [base, base+10000)
				contractSample(base, 12_000, "0", 7),
			},
			Run: func(t *testing.T, s Store, base int64, logf func(string, ...any)) {
				got, err := s.QueryRange(contractMetric, map[string]string{"gpu": "0"}, base, at(base, 20_000), 10_000)
				if err != nil {
					t.Fatalf("query: %v", err)
				}
				if len(got) != 1 {
					t.Fatalf("series = %d, want 1: %+v", len(got), got)
				}
				pts := got[0].Points
				if len(pts) != 2 {
					t.Fatalf("buckets = %d, want 2: %+v", len(pts), pts)
				}
				// Bucket boundaries are (ts/step)*step in absolute ms, so the
				// expected bucket starts are derived from base the same way.
				if pts[0] != (Point{TimeMS: bucketStart(base, 10_000), Value: 3}) {
					t.Fatalf("bucket 0 = %+v, want {%d 3}", pts[0], bucketStart(base, 10_000))
				}
				if pts[1] != (Point{TimeMS: bucketStart(at(base, 10_000), 10_000), Value: 7}) {
					t.Fatalf("bucket 1 = %+v, want {%d 7}", pts[1], bucketStart(at(base, 10_000), 10_000))
				}
			},
		},
		{
			Name: "step must be positive",
			Samples: []Sample{
				contractSample(base, 1000, "0", 1),
			},
			Run: func(t *testing.T, s Store, base int64, logf func(string, ...any)) {
				if _, err := s.QueryRange(contractMetric, nil, base, at(base, 10_000), 0); err == nil {
					t.Fatal("stepMS=0 accepted; want an error")
				}
				if _, err := s.QueryRange(contractMetric, nil, base, at(base, 10_000), -5); err == nil {
					t.Fatal("negative stepMS accepted; want an error")
				}
			},
		},
		{
			Name: "latest returns the newest sample at or after since, per series",
			Samples: []Sample{
				contractSample(base, 10_000, "0", 1),
				contractSample(base, 20_000, "0", 2),
				contractSample(base, 15_000, "1", 9),
			},
			Run: func(t *testing.T, s Store, base int64, logf func(string, ...any)) {
				got, err := s.QueryLatest(contractMetric, nil, base)
				if err != nil {
					t.Fatalf("latest: %v", err)
				}
				byGPU := map[string]LatestPoint{}
				for _, p := range got {
					byGPU[p.Labels["gpu"]] = p
				}
				if len(byGPU) != 2 {
					t.Fatalf("series = %d, want 2: %+v", len(byGPU), got)
				}
				if p := byGPU["0"]; p.Value != 2 || p.TimeMS != at(base, 20_000) {
					t.Fatalf("gpu 0 latest = %+v, want {%d 2}", p, at(base, 20_000))
				}
				if p := byGPU["1"]; p.Value != 9 || p.TimeMS != at(base, 15_000) {
					t.Fatalf("gpu 1 latest = %+v, want {%d 9}", p, at(base, 15_000))
				}
			},
		},
		{
			Name: "latest honours since and the as-of bound",
			Samples: []Sample{
				contractSample(base, 10_000, "0", 1),
				contractSample(base, 60_000, "0", 6),
				contractSample(base, 120_000, "0", 12),
			},
			Run: func(t *testing.T, s Store, base int64, logf func(string, ...any)) {
				// since past the first sample excludes it but not the rest.
				got, err := s.QueryLatest(contractMetric, nil, at(base, 11_000))
				if err != nil {
					t.Fatalf("latest since: %v", err)
				}
				if len(got) != 1 || got[0].Value != 12 {
					t.Fatalf("since latest = %+v, want the 120s sample", got)
				}
				// as-of bounds the answer before the newest sample.
				got, err = s.QueryLatest(contractMetric, nil, base, at(base, 61_000))
				if err != nil {
					t.Fatalf("latest as-of: %v", err)
				}
				if len(got) != 1 || got[0].Value != 6 || got[0].TimeMS != at(base, 60_000) {
					t.Fatalf("as-of latest = %+v, want {%d 6}", got, at(base, 60_000))
				}
			},
		},
		{
			Name: "latest rejects more than one as-of",
			Samples: []Sample{
				contractSample(base, 1000, "0", 1),
			},
			Run: func(t *testing.T, s Store, base int64, logf func(string, ...any)) {
				if _, err := s.QueryLatest(contractMetric, nil, base, at(base, 1000), at(base, 2000)); err == nil {
					t.Fatal("two as-of values accepted; want an error")
				}
			},
		},
		{
			Name: "latest filters by exact label matcher",
			Samples: []Sample{
				contractSample(base, 1000, "0", 11),
				contractSample(base, 1000, "1", 22),
			},
			Run: func(t *testing.T, s Store, base int64, logf func(string, ...any)) {
				got, err := s.QueryLatest(contractMetric, map[string]string{"gpu": "1"}, base)
				if err != nil {
					t.Fatalf("latest: %v", err)
				}
				if len(got) != 1 || got[0].Labels["gpu"] != "1" || got[0].Value != 22 {
					t.Fatalf("filtered latest = %+v, want only gpu=1 value 22", got)
				}
			},
		},
	}
}

// bucketStart is a timestamp's bucket boundary for step: the same arithmetic
// both implementations use.
func bucketStart(tsMS, stepMS int64) int64 { return (tsMS / stepMS) * stepMS }

// assertValues checks the point values in order, ignoring timestamps (each
// case pins timestamps where they matter).
func assertValues(t *testing.T, pts []Point, want []float64) {
	t.Helper()
	if len(pts) != len(want) {
		t.Fatalf("points = %d, want %d: %+v", len(pts), len(want), pts)
	}
	for i, p := range pts {
		if p.Value != want[i] {
			t.Fatalf("point %d value = %v, want %v", i, p.Value, want[i])
		}
	}
}

// SortSeriesByLabels orders a QueryRange answer canonically, for
// implementations whose storage order is not the case's: the contract is
// about the answer, not its row order.
func SortSeriesByLabels(series []Series) {
	sort.SliceStable(series, func(i, j int) bool {
		return labelKey(series[i].Labels) < labelKey(series[j].Labels)
	})
}

func labelKey(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := ""
	for _, k := range keys {
		out += k + "=" + labels[k] + ";"
	}
	return out
}

// RunContractCases runs every contract case against a fresh store from open,
// with the given time origin. base=0 for an embedded store; a recent instant
// for a real VictoriaMetrics, which drops samples outside its retention.
//
// base is snapped DOWN to a multiple of contractStepAlignment (the largest
// step any case uses). The cases assert exact bucket boundaries, and a
// bucket is (ts/step)*step in absolute time: with a misaligned base the
// samples a case intends to be co-bucketed land in different buckets, so
// the "last value wins" assertion would be testing the alignment rather
// than the store. Snapping keeps every case's intent (and both
// implementations agree because both use the same formula).
func RunContractCases(t *testing.T, base int64, open func(t *testing.T) Store) {
	t.Helper()
	base = base / contractStepAlignment * contractStepAlignment
	for _, c := range ContractCases(base) {
		t.Run(c.Name, func(t *testing.T) {
			s := open(t)
			if len(c.Samples) > 0 {
				if err := s.WriteBatch(c.Samples); err != nil {
					t.Fatalf("write: %v", err)
				}
			}
			c.Run(t, s, base, t.Logf)
		})
	}
}

// contractStepAlignment is the largest step any case uses (the bucketing
// case's 10s); base must be a multiple of it for co-bucketing to hold.
const contractStepAlignment = 10_000
