package app

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"aiseed.ai/aiseed/internal/server/tsdb"
)

// startTestVM runs a minimal in-memory VictoriaMetrics for tests that must
// read back what the server wrote (the import/export round trip, ADR 0085):
// JSON lines in, JSON lines out, values as VM quotes them.
func startTestVM(t *testing.T) string {
	t.Helper()
	var mu sync.Mutex
	stored := map[string]vmTestLine{} // series key -> merged samples
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/import" && r.Method == http.MethodPost:
			body := r.Body
			if r.Header.Get("Content-Encoding") == "gzip" {
				zr, err := gzip.NewReader(body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				body = zr
			}
			dec := json.NewDecoder(body)
			for {
				var line vmTestLine
				if err := dec.Decode(&line); err != nil {
					break
				}
				mu.Lock()
				key := line.Labels["__name__"] + "\x00" + labelKey(line.Labels)
				stored[key] = mergeVMPoints(stored[key], line)
				mu.Unlock()
			}
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/api/v1/export" && r.Method == http.MethodGet:
			expr := r.URL.Query().Get("match[]")
			start, _ := strconv.ParseInt(r.URL.Query().Get("start"), 10, 64)
			end, _ := strconv.ParseInt(r.URL.Query().Get("end"), 10, 64)
			metric := expr
			matchers := map[string]string{}
			if i := strings.Index(expr, "{"); i >= 0 {
				metric = expr[:i]
				for _, p := range strings.Split(strings.TrimSuffix(expr[i+1:], "}"), ",") {
					if kv := strings.SplitN(p, "=", 2); len(kv) == 2 {
						matchers[kv[0]] = strings.Trim(kv[1], `"`)
					}
				}
			}
			mu.Lock()
			defer mu.Unlock()
			for _, line := range stored {
				if line.Labels["__name__"] != metric {
					continue
				}
				skip := false
				for k, v := range matchers {
					if line.Labels[k] != v {
						skip = true
					}
				}
				if skip {
					continue
				}
				out := vmTestLine{Labels: line.Labels}
				for i, ts := range line.Timestamps {
					if ts >= start && ts <= end {
						out.Values = append(out.Values, line.Values[i])
						out.Timestamps = append(out.Timestamps, ts)
					}
				}
				if len(out.Values) == 0 {
					continue
				}
				b, _ := json.Marshal(out)
				w.Write(append(b, '\n'))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// vmTestLine is one VM import/export line: labels with __name__ among them,
// equal-length values and timestamps in unix milliseconds.
type vmTestLine struct {
	Labels     map[string]string `json:"metric"`
	Values     []float64         `json:"values"`
	Timestamps []int64           `json:"timestamps"`
}

// mergeVMPoints merges one imported batch into a series, last write wins
// per timestamp (the VM import semantics).
func mergeVMPoints(into vmTestLine, line vmTestLine) vmTestLine {
	byTS := map[int64]float64{}
	var order []int64
	for i, ts := range into.Timestamps {
		if _, seen := byTS[ts]; !seen {
			order = append(order, ts)
		}
		byTS[ts] = into.Values[i]
	}
	for i, ts := range line.Timestamps {
		if _, seen := byTS[ts]; !seen {
			order = append(order, ts)
		}
		byTS[ts] = line.Values[i]
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	out := vmTestLine{Labels: line.Labels}
	for _, ts := range order {
		out.Timestamps = append(out.Timestamps, ts)
		out.Values = append(out.Values, byTS[ts])
	}
	return out
}

// memTSDB is a metrics store that records what it is written and answers
// reads from memory: enough for tests that seed samples and read them back
// without standing up a VictoriaMetrics.
type memTSDB struct {
	mu      sync.Mutex
	samples []tsdb.Sample
}

func (m *memTSDB) WriteBatch(samples []tsdb.Sample) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.samples = append(m.samples, samples...)
	return nil
}

func (m *memTSDB) QueryRange(metric string, matchers map[string]string, startMS, endMS, stepMS int64) ([]tsdb.Series, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	byLabels := map[string][]tsdb.Point{}
	for _, s := range m.samples {
		if s.Metric != metric || s.TimeMS < startMS || s.TimeMS > endMS || !matchesSample(s.Labels, matchers) {
			continue
		}
		labels := labelKey(s.Labels)
		byLabels[labels] = append(byLabels[labels], tsdb.Point{TimeMS: s.TimeMS, Value: s.Value})
	}
	out := make([]tsdb.Series, 0, len(byLabels))
	for labels, pts := range byLabels {
		sort.Slice(pts, func(i, j int) bool { return pts[i].TimeMS < pts[j].TimeMS })
		out = append(out, tsdb.Series{Labels: unlabelKey(labels), Points: pts})
	}
	sort.Slice(out, func(i, j int) bool { return labelKey(out[i].Labels) < labelKey(out[j].Labels) })
	return out, nil
}

func (m *memTSDB) QueryLatest(metric string, matchers map[string]string, sinceMS int64, asOfMS ...int64) ([]tsdb.LatestPoint, error) {
	series, err := m.QueryRange(metric, matchers, sinceMS, 1<<62, stepForLatest())
	if err != nil {
		return nil, err
	}
	end := int64(1 << 62)
	if len(asOfMS) == 1 {
		end = asOfMS[0]
	}
	out := make([]tsdb.LatestPoint, 0, len(series))
	for _, s := range series {
		for i := len(s.Points) - 1; i >= 0; i-- {
			if s.Points[i].TimeMS <= end {
				out = append(out, tsdb.LatestPoint{Labels: s.Labels, Value: s.Points[i].Value, TimeMS: s.Points[i].TimeMS})
				break
			}
		}
	}
	return out, nil
}

func (m *memTSDB) Retain(context.Context, int64) error { return nil }
func (m *memTSDB) Close() error                        { return nil }

func stepForLatest() int64 { return 1 }

func matchesSample(labels, matchers map[string]string) bool {
	for k, v := range matchers {
		if labels[k] != v {
			return false
		}
	}
	return true
}

func labelKey(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte(0)
		b.WriteString(labels[k])
	}
	return b.String()
}

func unlabelKey(key string) map[string]string {
	out := map[string]string{}
	parts := strings.Split(key, "\x00")
	for i := 0; i+1 < len(parts); i += 2 {
		out[parts[i]] = parts[i+1]
	}
	return out
}
