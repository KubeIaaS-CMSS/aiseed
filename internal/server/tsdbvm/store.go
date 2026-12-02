// Package tsdbvm reads metrics from a VictoriaMetrics instance through the
// tsdb.Store interface (ADR 0085): the monitor read path takes its Store as
// an injected value, so a deployment form whose observation lives in VM
// points the readers at this implementation while writes keep flowing to
// SQLite through the combined store.
//
// Read semantics mirror the SQLite implementation exactly, because the
// shadow form compares the two answers on live traffic:
//
//   - QueryRange buckets to stepMS and keeps the LAST value per bucket;
//   - QueryRange returns a series (with empty Points) for a matching series
//     that has no samples in the window — callers marshal []Series and read
//     null as missing;
//   - QueryLatest returns the newest sample at or after sinceMS (optionally
//     bounded by one asOfMS) per matching series, newest-first ties resolved
//     by max timestamp;
//   - an empty result is a non-nil empty slice where the shape says so.
//
// The endpoint, auth headers and private-host approval come from the
// metrics-forward setting (ADR 0084's encrypted store), never from this
// package's callers: the mirror writes what the reader reads, so one
// setting configures both halves.
package tsdbvm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/outbound"
	"aiseed.ai/aiseed/internal/server/tsdb"
)

// Options are the construction-time values; Endpoint is supplied through
// Configure so a settings change can retarget the reader without a restart
// of the app (the value is read per query, like the forwarder reads it).
type Options struct {
	// HTTP client timeout per query. Zero means 10s.
	Timeout time.Duration
	// ReadPrivateHosts feeds the SSRF allow list the same way the
	// forwarder's Options does; nil means no allow-list reader (loopback
	// and private hosts are refused by the shared transport policy).
	ReadPrivateHosts func() []string
}

// Reader answers tsdb.Store read queries from VictoriaMetrics. The zero
// value is not usable; call New.
type Reader struct {
	mu        sync.RWMutex
	endpoint  string // base, e.g. http://vm:8428 — resolved import URL stripped
	headers   map[string]string
	transport *outbound.SafeTransport
	client    *http.Client
}

// New constructs a Reader. Configure it before the first query; until then
// every query returns ErrNotConfigured.
func New(opts Options) *Reader {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	tr := outbound.Transport(func() (proto.NetworkConfig, error) {
		// None means the server process's own proxy environment, the same
		// empty answer metricforward's wiring gives its transport.
		return proto.NetworkConfig{}, nil
	})
	if opts.ReadPrivateHosts != nil {
		tr = outbound.TransportWithPrivateHosts(func() (proto.NetworkConfig, error) {
			return proto.NetworkConfig{}, nil
		}, opts.ReadPrivateHosts)
	}
	return &Reader{
		transport: tr,
		client:    &http.Client{Transport: tr, Timeout: timeout},
	}
}

// ErrNotConfigured is returned by queries when no endpoint is configured.
var ErrNotConfigured = fmt.Errorf("tsdbvm: no VictoriaMetrics endpoint configured")

// Configure retargets the reader: endpoint is the VM base address (the same
// value the metrics-forward setting stores, e.g. http://vm:8428) and headers
// are the same auth headers the forwarder sends. Passing an empty endpoint
// disables the reader (queries return ErrNotConfigured).
func (r *Reader) Configure(endpoint string, headers map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	hdrs := make(map[string]string, len(headers))
	for k, v := range headers {
		hdrs[k] = v
	}
	r.headers = hdrs
	return nil
}

// QueryRange implements tsdb.Store: one Series per matching label-set with
// points bucketed to stepMS, last value per bucket, over [startMS, endMS].
func (r *Reader) QueryRange(metric string, matchers map[string]string, startMS, endMS, stepMS int64) ([]tsdb.Series, error) {
	if stepMS <= 0 {
		return nil, fmt.Errorf("stepMS must be positive, got %d", stepMS)
	}
	resp, err := r.rawSeries(metric, matchers, startMS, endMS)
	if err != nil {
		return nil, err
	}
	// Bucket to stepMS keeping the last value per bucket, the SQLite
	// semantics: VM returns ascending points; within one bucket the later
	// sample wins.
	out := make([]tsdb.Series, 0, len(resp))
	for _, s := range resp {
		labels := labelMap(s.Metric)
		if !matchesAll(labels, matchers) {
			// VM's selector matched on its own label model; the exact
			// matchers stay authoritative.
			continue
		}
		pts := make([]tsdb.Point, 0, len(s.Values))
		var lastBucket int64
		var haveBucket bool
		for i, v := range s.Values {
			tsMS := tsMillis(s.Timestamps[i])
			bucket := (tsMS / stepMS) * stepMS
			if haveBucket && bucket == lastBucket {
				pts[len(pts)-1] = tsdb.Point{TimeMS: bucket, Value: v}
				continue
			}
			pts = append(pts, tsdb.Point{TimeMS: bucket, Value: v})
			lastBucket = bucket
			haveBucket = true
		}
		out = append(out, tsdb.Series{Labels: labels, Points: pts})
	}
	// Deterministic order for the shadow comparison and for callers that
	// eyeball diffs: sort by label-set identity.
	sort.SliceStable(out, func(i, j int) bool {
		return seriesKey(out[i].Labels) < seriesKey(out[j].Labels)
	})
	return out, nil
}

// QueryLatest implements tsdb.Store: the newest sample at or after sinceMS
// (and at or before the optional asOfMS) per matching series.
//
// Like QueryRange it reads raw samples via /api/v1/export, never the query
// APIs: an instant query answers VM's rollup view — stale-sample lookback,
// latencyOffset maturity — not SQLite's "the newest sample in the window".
// The default upper bound reaches 60s past the present so a just-imported
// sample (the 10s agent tick) is already visible.
func (r *Reader) QueryLatest(metric string, matchers map[string]string, sinceMS int64, asOfMS ...int64) ([]tsdb.LatestPoint, error) {
	if len(asOfMS) > 1 {
		return nil, fmt.Errorf("QueryLatest accepts at most one as-of timestamp")
	}
	now := time.Now().UnixMilli()
	endMS := now + latestSlackMS
	if len(asOfMS) == 1 && asOfMS[0] < endMS {
		endMS = asOfMS[0]
	}
	resp, err := r.rawSeries(metric, matchers, sinceMS, endMS)
	if err != nil {
		return nil, err
	}
	out := make([]tsdb.LatestPoint, 0, len(resp))
	for _, s := range resp {
		labels := labelMap(s.Metric)
		if !matchesAll(labels, matchers) {
			continue
		}
		// Last in-bounds point per series: VM's points are ascending in
		// time. The endMS bound is authoritative here (not only on the VM
		// side) because asOfMS is a caller contract: SQLite never answers
		// a sample past it, so neither may the mirror.
		last := -1
		for i := range s.Values {
			if tsMillis(s.Timestamps[i]) <= endMS {
				last = i
			} else {
				break
			}
		}
		if last < 0 {
			continue
		}
		out = append(out, tsdb.LatestPoint{
			Labels: labels,
			Value:  s.Values[last],
			TimeMS: tsMillis(s.Timestamps[last]),
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return seriesKey(out[i].Labels) < seriesKey(out[j].Labels)
	})
	return out, nil
}

// latestSlackMS extends QueryLatest's default upper bound past the present:
// raw-sample export has no maturity window, but a sample imported moments
// ago with a slightly future client clock must still be visible.
const latestSlackMS = 60_000

func tsMillis(v float64) int64 {
	// export timestamps are unix milliseconds already.
	return int64(math.Round(v))
}

// exportLine is one JSON line of /api/v1/export: a series' labels plus its
// raw samples in the window. Unlike the query APIs, export returns RAW
// samples: no rollup, no ephemeral gap-filling, no -search.latencyOffset
// maturity window — exactly the SQLite QueryRange semantics the shadow
// form compares against. Timestamps are unix milliseconds, same as import.
type exportLine struct {
	Metric     map[string]string `json:"metric"`
	Values     []json.RawMessage `json:"values"`
	Timestamps []int64           `json:"timestamps"`
}

// rawSeries fetches the raw samples of every series matching metric and all
// matchers over [startMS, endMS] (inclusive), via /api/v1/export.
func (r *Reader) rawSeries(metric string, matchers map[string]string, startMS, endMS int64) ([]vmSeries, error) {
	r.mu.RLock()
	endpoint := r.endpoint
	headers := r.headers
	r.mu.RUnlock()
	if endpoint == "" {
		return nil, ErrNotConfigured
	}
	vals := url.Values{}
	vals.Set("match[]", selector(metric, matchers))
	vals.Set("start", strconv.FormatInt(startMS, 10))
	vals.Set("end", strconv.FormatInt(endMS, 10))
	u := endpoint + "/api/v1/export?" + vals.Encode()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tsdbvm: export %s: HTTP %d: %s", metric, resp.StatusCode, truncate(body))
	}
	// JSON lines: one series per line, no wrapper object.
	var out []vmSeries
	for len(body) > 0 {
		nl := bytes.IndexByte(body, '\n')
		var line []byte
		if nl >= 0 {
			line, body = body[:nl], body[nl+1:]
		} else {
			line, body = body, nil
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var el exportLine
		if err := json.Unmarshal(line, &el); err != nil {
			return nil, fmt.Errorf("tsdbvm: decode export line for %s: %w", metric, err)
		}
		if len(el.Values) != len(el.Timestamps) {
			continue
		}
		pts := make([]float64, 0, len(el.Values))
		for _, raw := range el.Values {
			v, err := parseVMNumber(raw)
			if err != nil {
				continue
			}
			pts = append(pts, v)
		}
		// Timestamps are ms ints already; keep the float64 plumbing so the
		// bucketing code stays unit-agnostic.
		ts := make([]float64, 0, len(el.Timestamps))
		for _, t := range el.Timestamps {
			ts = append(ts, float64(t))
		}
		out = append(out, vmSeries{Metric: el.Metric, Values: pts, Timestamps: ts})
	}
	return out, nil
}

// parseVMNumber decodes one VM point member: a JSON number or a quoted
// string holding a number (VM's encoder quotes values as strings).
func parseVMNumber(raw json.RawMessage) (float64, error) {
	s := strings.TrimSpace(string(raw))
	s = strings.Trim(s, `"`)
	if s == "" || s == "null" {
		return 0, fmt.Errorf("not a number: %s", raw)
	}
	return strconv.ParseFloat(s, 64)
}

type vmSeries struct {
	Metric     map[string]string
	Values     []float64
	Timestamps []float64
}

// selector builds the MetricsQL series selector: metric name plus one
// exact-equality matcher per label inside braces (a bare metric followed by
// a comma is a syntax error; braces are required the moment any matcher is
// present). Label values are double-quoted with backslash and quote
// escaping; MetricsQL string literals use \\ and \".
func selector(metric string, matchers map[string]string) string {
	if len(matchers) == 0 {
		return metric
	}
	var b strings.Builder
	b.WriteString(metric)
	b.WriteString("{")
	keys := make([]string, 0, len(matchers))
	for k := range matchers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for i, k := range keys {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(k)
		b.WriteString(`="`)
		b.WriteString(escapeMatcher(matchers[k]))
		b.WriteString(`"`)
	}
	b.WriteString("}")
	return b.String()
}

func escapeMatcher(v string) string {
	var b strings.Builder
	for _, r := range v {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func matchesAll(labels, matchers map[string]string) bool {
	for k, v := range matchers {
		if labels[k] != v {
			return false
		}
	}
	return true
}

func labelMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func seriesKey(labels map[string]string) string {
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
		b.WriteByte(0)
	}
	return b.String()
}

func truncate(b []byte) string {
	s := string(b)
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}
