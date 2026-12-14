package testenv

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// vmTestLine is one VictoriaMetrics import/export JSON line: labels with
// __name__ among them, equal-length values and timestamps in unix
// milliseconds.
type vmTestLine struct {
	Labels     map[string]string `json:"metric"`
	Values     []float64         `json:"values"`
	Timestamps []int64           `json:"timestamps"`
}

// newTestVL is a minimal VictoriaLogs stand-in (ADR 0086): the one log
// store every assembly needs. It keeps jsonline rows and answers the
// LogsQL subset the reader emits, so tests exercise the real write/read
// round trip without a VictoriaLogs binary.
func newTestVL(t testing.TB) string {
	t.Helper()
	var mu sync.Mutex
	var rows []map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/insert/jsonline":
			body := io.Reader(r.Body)
			if r.Header.Get("Content-Encoding") == "gzip" {
				zr, err := gzip.NewReader(r.Body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				defer zr.Close()
				body = zr
			}
			dec := json.NewDecoder(body)
			var incoming []map[string]string
			for {
				var row map[string]string
				if err := dec.Decode(&row); err != nil {
					if err == io.EOF {
						break
					}
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				incoming = append(incoming, row)
			}
			mu.Lock()
			rows = append(rows, incoming...)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case "/select/logsql/query", "/select/logsql/hits":
			mu.Lock()
			stored := append([]map[string]string(nil), rows...)
			mu.Unlock()
			if err := vlServeRead(w, r, stored); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
			}

		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// StartVictoriaStores exposes the harness's in-memory VM and VL endpoints to
// package-level contract tests that build serverapp.Config directly.
func StartVictoriaStores(t testing.TB) (metrics, logs string) {
	t.Helper()
	return newTestVM(t), newTestVL(t)
}

func vlGroupRows(rows []map[string]string, by string) []map[string]string {
	counts := make(map[string]int, len(rows))
	keys := make([]string, 0, len(rows))
	for _, row := range rows {
		key := row[by]
		if _, exists := counts[key]; !exists {
			keys = append(keys, key)
		}
		counts[key]++
	}
	sort.SliceStable(keys, func(i, j int) bool {
		if counts[keys[i]] != counts[keys[j]] {
			return counts[keys[i]] > counts[keys[j]]
		}
		return keys[i] < keys[j]
	})
	out := make([]map[string]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, map[string]string{by: key, "n": strconv.Itoa(counts[key])})
	}
	return out
}

func vlTestRowTime(row map[string]string) int64 {
	parsed, err := time.Parse(time.RFC3339Nano, row["_time"])
	if err != nil {
		return 0
	}
	return parsed.UnixMilli()
}

// newTestVM runs a minimal in-memory VictoriaMetrics (ADR 0085): JSON lines
// in over /api/v1/import, JSON lines out over /api/v1/export, last write
// wins per timestamp. The harness server writes here; tests read back
// through the same round trip production takes.
func newTestVM(t testing.TB) string {
	t.Helper()
	var mu sync.Mutex
	stored := map[string]vmTestLine{} // series key -> merged samples
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/import" && r.Method == http.MethodPost:
			body := io.Reader(r.Body)
			if r.Header.Get("Content-Encoding") == "gzip" {
				zr, err := gzip.NewReader(r.Body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				defer zr.Close()
				body = zr
			}
			dec := json.NewDecoder(body)
			for {
				var line vmTestLine
				if err := dec.Decode(&line); err != nil {
					if err == io.EOF {
						break
					}
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				if len(line.Values) != len(line.Timestamps) || len(line.Values) == 0 || line.Labels["__name__"] == "" {
					http.Error(w, "invalid metric samples", http.StatusBadRequest)
					return
				}
				mu.Lock()
				key := line.Labels["__name__"] + "\x00" + vmLabelKey(line.Labels)
				stored[key] = vmMerge(stored[key], line)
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

// vmMerge merges one imported batch into a series, last write wins per
// timestamp (the VM import semantics).
func vmMerge(into, line vmTestLine) vmTestLine {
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

func vmLabelKey(labels map[string]string) string {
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
