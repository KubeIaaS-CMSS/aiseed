//go:build docker

package tsdbvm

// The shared tsdb contract (internal/server/tsdb/contract.go) run against a
// REAL VictoriaMetrics: the same 8 cases SQLite passes, answered by the real
// export engine instead of the fake. This is the strongest form of ADR 0085
// decision 4's claim — "the mirror answers what the monitor reads" — because
// the fake can only confirm the adapter's own logic, not VM's.
//
//	docker run -d --rm -p 18428:8428 victoriametrics/victoria-metrics:latest
//	TEST_VM_BASE=http://127.0.0.1:18428 go test -tags docker -count=1 \
//	  -run TestRealVMContract ./internal/server/tsdbvm/

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/tsdb"
)

func TestRealVMContract(t *testing.T) {
	base := realVMBase(t)
	// A real VM drops samples outside its retention, so the contract's time
	// origin is a recent instant instead of the epoch: offset 0 is ten
	// minutes ago, giving the cases room for their 120s spans and the
	// visibility wait without reaching into the future.
	origin := time.Now().Add(-10 * time.Minute).UnixMilli()
	tsdb.RunContractCases(t, origin, func(t *testing.T) tsdb.Store {
		// Each case gets its own metric name so no case sees another's
		// samples: the docker VM persists across cases and runs.
		suffix := fmt.Sprintf("%d", time.Now().UnixNano())
		r := New(Options{ReadPrivateHosts: func() []string { return []string{"127.0.0.1"} }})
		if err := r.Configure(base, nil); err != nil {
			t.Fatalf("configure: %v", err)
		}
		return &realContractStore{t: t, vmURL: base, r: r, suffix: suffix, origin: origin}
	})
}

// realContractStore writes to the container's /api/v1/import and reads via
// the adapter, renaming every metric with a per-case suffix so the shared
// cases' fixed names cannot collide with each other or with earlier runs.
type realContractStore struct {
	t      *testing.T
	vmURL  string // the VictoriaMetrics base address
	r      *Store
	suffix string
	// origin is the contract's time base, needed to window the visibility
	// poll over the samples this case just wrote.
	origin int64
}

func (s *realContractStore) suffixMetric(metric string) string {
	if metric == "" {
		return metric
	}
	return metric + "_" + s.suffix
}

func (s *realContractStore) WriteBatch(samples []tsdb.Sample) error {
	// One import line per (metric, label set), samples ascending.
	type key struct{ metric, labels string }
	grouped := map[key]*importLineBody{}
	for _, sm := range samples {
		metric := s.suffixMetric(sm.Metric)
		labels := make([]string, 0, len(sm.Labels))
		for k, v := range sm.Labels {
			labels = append(labels, k+"="+v)
		}
		sort.Strings(labels)
		k := key{metric: metric, labels: strings.Join(labels, ",")}
		line, ok := grouped[k]
		if !ok {
			full := make(map[string]string, len(sm.Labels)+1)
			for lk, lv := range sm.Labels {
				full[lk] = lv
			}
			full["__name__"] = metric
			line = &importLineBody{Metric: full}
			grouped[k] = line
		}
		line.Values = append(line.Values, sm.Value)
		line.Timestamps = append(line.Timestamps, sm.TimeMS)
	}
	for _, line := range grouped {
		body, err := json.Marshal(line)
		if err != nil {
			return err
		}
		importLine(s.t, s.vmURL, string(body))
	}
	// VM makes fresh samples visible after a short delay; wait for this
	// case's data before the assertions run. The window starts well before
	// origin: RunContractCases aligns base DOWN to the step alignment, so a
	// case's first samples can sit up to 10s before origin and a window
	// starting at origin would miss them on most phases of the clock.
	waitForExportVisible(s.t, func() (int, error) {
		got, err := s.r.QueryRange(s.suffixMetric("aiseed_contract_metric"), nil, s.origin-60_000, s.origin+200_000, 1000)
		if err != nil {
			return 0, err
		}
		return len(got), nil
	}, 1, 20*time.Second)
	return nil
}

// importLineBody is VM's /api/v1/import JSON-line shape.
type importLineBody struct {
	Metric     map[string]string `json:"metric"`
	Values     []float64         `json:"values"`
	Timestamps []int64           `json:"timestamps"`
}

func (s *realContractStore) QueryRange(metric string, matchers map[string]string, startMS, endMS, stepMS int64) ([]tsdb.Series, error) {
	// The case passes the un-suffixed name; translate to this case's metric.
	return s.r.QueryRange(s.suffixMetric(metric), matchers, startMS, endMS, stepMS)
}

func (s *realContractStore) QueryLatest(metric string, matchers map[string]string, sinceMS int64, asOfMS ...int64) ([]tsdb.LatestPoint, error) {
	return s.r.QueryLatest(s.suffixMetric(metric), matchers, sinceMS, asOfMS...)
}

func (s *realContractStore) Retain(context.Context, int64) error { return nil }
func (s *realContractStore) Close() error                        { return nil }
