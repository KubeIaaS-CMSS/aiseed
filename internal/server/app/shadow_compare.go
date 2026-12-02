package app

import (
	"context"
	"log/slog"
	"math"
	"sync/atomic"
	"time"

	"aiseed.ai/aiseed/internal/server/tsdb"
	"aiseed.ai/aiseed/internal/server/tsdbvm"
)

// shadowCompare is the ADR 0085 "shadow" read form: the monitor read path
// keeps answering from SQLite (the source of truth) while a background
// sampler runs the same QueryRange/QueryLatest against VictoriaMetrics and
// counts what diverges. The comparison exists to soak the VM adapter on
// live data before a deployment switches to the vm form; it never blocks
// or fails a monitor read.
type shadowCompare struct {
	truth  tsdb.Store
	mirror *tsdbvm.Reader
	log    *slog.Logger

	// probes are (metric, matchers) pairs sampled each round; seeded by the
	// constructor from the families the monitor pages actually read.
	probes []shadowProbe

	compared atomic.Uint64
	diverged atomic.Uint64
	errored  atomic.Uint64
}

type shadowProbe struct {
	metric   string
	matchers map[string]string
}

// shadowRoundEvery paces the sampler: each round runs each probe's latest
// read on both stores. 30s keeps the shadow cost a few cheap queries per
// minute — the point is steady soak, not exhaustive diffing.
const shadowRoundEvery = 30 * time.Second

func newShadowCompare(truth tsdb.Store, mirror *tsdbvm.Reader) *shadowCompare {
	return &shadowCompare{
		truth:  truth,
		mirror: mirror,
		// The monitor pages' most-read families (monitor/overview_service.go
		// and window_fetch.go): a spread of gauge, counter and latest reads.
		probes: []shadowProbe{
			{metric: "aiseed_proxy_requests_total"},
			{metric: "aiseed_node_cpu_busy_percent"},
			{metric: "aiseed_gpu_utilization"},
			{metric: "aiseed_infer_requests_success_total"},
		},
	}
}

// counts returns the sampler's counters for /metrics exposition.
func (s *shadowCompare) counts() (compared, diverged, errored uint64) {
	return s.compared.Load(), s.diverged.Load(), s.errored.Load()
}

// run samples until ctx ends. Failures on the mirror side count as errors,
// never panics: a VM that is down is a soak finding, not a crash.
func (s *shadowCompare) run(ctx context.Context, log *slog.Logger) {
	s.log = log
	if log == nil {
		s.log = slog.Default()
	}
	ticker := time.NewTicker(shadowRoundEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.round(time.Now())
		}
	}
}

func (s *shadowCompare) round(now time.Time) {
	for _, p := range s.probes {
		s.compareLatest(p, now)
	}
}

// compareLatest runs one QueryLatest on both stores over the same window
// and compares the answers per series. Series presence, timestamp and value
// must match; a small float tolerance absorbs encoding round-trips.
func (s *shadowCompare) compareLatest(p shadowProbe, now time.Time) {
	const window = 15 * time.Minute
	since := now.Add(-window).UnixMilli()
	truth, errT := s.truth.QueryLatest(p.metric, p.matchers, since)
	if errT != nil {
		// The truth side failing is not a shadow finding; skip the round.
		return
	}
	mirror, errM := s.mirror.QueryLatest(p.metric, p.matchers, since)
	s.compared.Add(1)
	if errM != nil {
		s.errored.Add(1)
		if s.log != nil {
			s.log.Info("shadow metrics read diverged", "metric", p.metric, "err", errM.Error())
		}
		return
	}
	if latestPointsEqual(truth, mirror) {
		return
	}
	s.diverged.Add(1)
	if s.log != nil {
		s.log.Warn("shadow metrics read diverged", "metric", p.metric,
			"truth", len(truth), "mirror", len(mirror))
	}
}

// latestPointsEqual compares two QueryLatest answers per series key. Order
// between the stores is not guaranteed, so the comparison is by label-set.
func latestPointsEqual(a, b []tsdb.LatestPoint) bool {
	if len(a) != len(b) {
		return false
	}
	byKey := make(map[string]tsdb.LatestPoint, len(a))
	for _, p := range a {
		byKey[pointKey(p.Labels)] = p
	}
	for _, p := range b {
		other, ok := byKey[pointKey(p.Labels)]
		if !ok {
			return false
		}
		if other.TimeMS != p.TimeMS {
			return false
		}
		if math.Abs(other.Value-p.Value) > 1e-9 {
			return false
		}
	}
	return true
}

func pointKey(labels map[string]string) string {
	return seriesKeyOf(labels)
}

func seriesKeyOf(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	var b []byte
	for _, k := range keys {
		b = append(b, k...)
		b = append(b, 0)
		b = append(b, labels[k]...)
		b = append(b, 0)
	}
	return string(b)
}
