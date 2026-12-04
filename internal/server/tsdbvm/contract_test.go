package tsdbvm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"aiseed.ai/aiseed/internal/server/tsdb"
)

// TestTSDBVMContract runs the shared tsdb contract (internal/server/tsdb/
// contract.go) against the VictoriaMetrics adapter, backed by an in-memory
// fake that speaks export's JSON-line format (ADR 0085 decision 4). The
// SQLite store passes the same cases, so a semantic divergence between the
// two implementations fails here.
func TestTSDBVMContract(t *testing.T) {
	tsdb.RunContractCases(t, 0, func(t *testing.T) tsdb.Store {
		fake := newContractVM(t)
		r := New(Options{ReadPrivateHosts: func() []string { return []string{"127.0.0.1"} }})
		if err := r.Configure(fake.URL, nil); err != nil {
			t.Fatalf("configure: %v", err)
		}
		return contractStore{r: r, vm: fake}
	})
}

// contractStore is the tsdb.Store a contract case writes to: WriteBatch
// lands in the fake VM's table, and reads go through the real adapter.
type contractStore struct {
	r  *Store
	vm *contractVM
}

func (c contractStore) WriteBatch(samples []tsdb.Sample) error {
	c.vm.write(samples)
	return nil
}
func (c contractStore) QueryRange(metric string, matchers map[string]string, startMS, endMS, stepMS int64) ([]tsdb.Series, error) {
	return c.r.QueryRange(metric, matchers, startMS, endMS, stepMS)
}
func (c contractStore) QueryLatest(metric string, matchers map[string]string, sinceMS int64, asOfMS ...int64) ([]tsdb.LatestPoint, error) {
	return c.r.QueryLatest(metric, matchers, sinceMS, asOfMS...)
}
func (c contractStore) Retain(context.Context, int64) error { return nil }
func (c contractStore) Close() error                        { return nil }

// contractVM is an in-memory series table speaking export's JSON-line
// format: it stores samples as written, groups them by label set, and
// filters by the selector's exact matchers plus the [start, end] window.
type contractVM struct {
	*httptest.Server
	mu     sync.Mutex
	series []contractSeries
}

type contractSeries struct {
	labels map[string]string
	// ts and vals stay parallel and sorted by ts (WriteBatch appends in
	// case order, which the cases keep ascending).
	ts   []int64
	vals []float64
}

func newContractVM(t *testing.T) *contractVM {
	t.Helper()
	vm := &contractVM{}
	vm.Server = httptest.NewServer(http.HandlerFunc(vm.serve))
	t.Cleanup(vm.Server.Close)
	return vm
}

func (v *contractVM) write(samples []tsdb.Sample) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, s := range samples {
		// The real VM stores a sample's metric name as its __name__ label;
		// the fake table does the same so the adapter's selector (which
		// matches on the name plus matchers) finds these series.
		labels := make(map[string]string, len(s.Labels)+1)
		for k, val := range s.Labels {
			labels[k] = val
		}
		labels["__name__"] = s.Metric
		idx := v.indexOfLocked(labels)
		if idx < 0 {
			v.series = append(v.series, contractSeries{labels: labels})
			idx = len(v.series) - 1
		}
		v.series[idx].ts = append(v.series[idx].ts, s.TimeMS)
		v.series[idx].vals = append(v.series[idx].vals, s.Value)
	}
}

func (v *contractVM) indexOfLocked(labels map[string]string) int {
	for i, s := range v.series {
		if len(s.labels) != len(labels) {
			continue
		}
		same := true
		for k, val := range labels {
			if s.labels[k] != val {
				same = false
				break
			}
		}
		if same {
			return i
		}
	}
	return -1
}

func (v *contractVM) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/v1/export" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	q := r.URL.Query()
	selector := q.Get("match[]")
	metric, matchers := parseContractSelector(selector)
	startMS, _ := strconv.ParseInt(q.Get("start"), 10, 64)
	endMS, _ := strconv.ParseInt(q.Get("end"), 10, 64)

	v.mu.Lock()
	defer v.mu.Unlock()
	for _, s := range v.series {
		if s.labels["__name__"] != metric {
			continue
		}
		if !labelsMatch(s.labels, matchers) {
			continue
		}
		type point struct {
			ts  int64
			val float64
		}
		var pts []point
		for i, ts := range s.ts {
			if startMS <= ts && ts <= endMS {
				pts = append(pts, point{ts: ts, val: s.vals[i]})
			}
		}
		if len(pts) == 0 {
			continue
		}
		var b strings.Builder
		b.WriteString(`{"metric":{`)
		first := true
		for k, val := range s.labels {
			if !first {
				b.WriteString(",")
			}
			first = false
			b.WriteString(strconv.Quote(k))
			b.WriteString(":")
			b.WriteString(strconv.Quote(val))
		}
		b.WriteString(`},"values":[`)
		for i, p := range pts {
			if i > 0 {
				b.WriteString(",")
			}
			b.WriteString(strconv.FormatFloat(p.val, 'f', -1, 64))
		}
		b.WriteString(`],"timestamps":[`)
		for i, p := range pts {
			if i > 0 {
				b.WriteString(",")
			}
			b.WriteString(strconv.FormatInt(p.ts, 10))
		}
		b.WriteString("]}\n")
		_, _ = w.Write([]byte(b.String()))
	}
}

// parseContractSelector splits `metric{k="v",...}` into the name and the
// exact matchers the case wrote.
func parseContractSelector(selector string) (string, map[string]string) {
	metric := selector
	matchers := map[string]string{}
	open := strings.Index(selector, "{")
	if open < 0 {
		return metric, matchers
	}
	metric = selector[:open]
	body := strings.TrimSuffix(selector[open+1:], "}")
	for _, part := range strings.Split(body, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		matchers[kv[0]] = strings.Trim(kv[1], `"`)
	}
	return metric, matchers
}

func labelsMatch(labels, matchers map[string]string) bool {
	for k, want := range matchers {
		if labels[k] != want {
			return false
		}
	}
	return true
}
