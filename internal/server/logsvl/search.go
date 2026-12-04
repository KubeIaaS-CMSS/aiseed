package logsvl

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"aiseed.ai/aiseed/internal/server/logstore"
)

// vlLog is one row of VictoriaLogs' stream+json response: _msg, _time and
// whatever flat fields the entry carried.
type vlLog map[string]string

// searchState carries the filter translated to LogsQL parts.
type searchState struct {
	query string // the translated text query (words/phrases/operators), or "*"
	// field filters, AND-composed onto the text query
	fieldFilters []string
}

// buildState translates the Filter into a LogsQL query. Field filters
// compose with AND; the time range arrives as HTTP params (start/end), not
// as query terms, so the histogram and page reads share one translation.
func buildState(f logstore.Filter) (searchState, error) {
	st := searchState{}
	q, err := translateQuery(f.Query)
	if err != nil {
		return st, err
	}
	st.query = q
	if f.Instance != "" {
		// Prefix match, the same semantics the SQLite path has: the UI
		// passes short IDs. A prefix filter keeps its * OUTSIDE the quoted
		// literal ("ctr-5"* matches a value prefix; "ctr-5*" would match
		// the literal string with the star in it).
		st.fieldFilters = append(st.fieldFilters, "instance:"+vlQuote(f.Instance)+"*")
	}
	if len(f.Instances) > 0 {
		quoted := make([]string, len(f.Instances))
		for i, inst := range f.Instances {
			quoted[i] = vlQuote(inst)
		}
		st.fieldFilters = append(st.fieldFilters, "instance:in("+strings.Join(quoted, ",")+")")
	}
	if f.Node != "" {
		st.fieldFilters = append(st.fieldFilters, "node:"+vlQuote(f.Node))
	}
	if f.Source != "" {
		st.fieldFilters = append(st.fieldFilters, "source:"+vlQuote(f.Source))
	}
	if f.Level != "" {
		// >= semantics: the SQLite path ranks levels and compares; the set
		// of levels at or above the bound is enumerated explicitly. The
		// unknown-level row ("-1" rank) never matches a Level filter in
		// SQLite either, so it does not match here.
		st.fieldFilters = append(st.fieldFilters, "level:in("+levelSetAtOrAbove(f.Level)+")")
	}
	return st, nil
}

// levelsAscending is the severity order, mirroring rankOf in the SQLite
// implementation (query.go): debug < info < warn < error < fatal, with
// unknown ranking below everything.
var levelsAscending = []string{"debug", "info", "warn", "error", "fatal"}

// levelSetAtOrAbove returns the comma-joined quoted levels at or above the
// bound. An unrecognized bound yields the bound itself (no rows match, the
// same as SQLite's -1 rank comparing false).
func levelSetAtOrAbove(level string) string {
	idx := -1
	for i, l := range levelsAscending {
		if l == level {
			idx = i
			break
		}
	}
	if idx < 0 {
		return vlQuote(level)
	}
	out := make([]string, 0, len(levelsAscending)-idx)
	for _, l := range levelsAscending[idx:] {
		out = append(out, vlQuote(l))
	}
	return strings.Join(out, ",")
}

// vlQuote renders a LogsQL string literal (used inside field filters).
func vlQuote(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// composeQuery joins the text query and field filters with AND, wrapping
// the text query in parentheses when it carries operators of its own.
func (st searchState) composeQuery() string {
	if len(st.fieldFilters) == 0 {
		return st.query
	}
	q := st.query
	if q != "*" && strings.ContainsAny(q, " ()") {
		q = "(" + q + ")"
	}
	return strings.Join(append([]string{q}, st.fieldFilters...), " AND ")
}

// validate mirrors logstore.Filter.validate's public contract (the method
// itself is unexported there): Instance and Instances are mutually
// exclusive, and Instances is capped.
func validate(f logstore.Filter) error {
	if f.Instance != "" && len(f.Instances) > 0 {
		return fmt.Errorf("instance and instances are mutually exclusive")
	}
	if len(f.Instances) > logstore.MaxInstances {
		return fmt.Errorf("instances filter accepts at most %d entries", logstore.MaxInstances)
	}
	return nil
}

// Search returns the newest-first page for the filter. Arrival order is
// what the SQLite path keys pagination on (rowid); VictoriaLogs has no
// rowid, so pages key on _time descending — the contract test accepts
// either ordering within a page as long as newest-first holds.
func (r *Reader) Search(filter logstore.Filter) (logstore.Result, error) {
	if err := validate(filter); err != nil {
		return logstore.Result{}, err
	}
	st, err := buildState(filter)
	if err != nil {
		return logstore.Result{}, err
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = logstore.DefaultLimit
	}
	if limit > logstore.MaxLimit {
		limit = logstore.MaxLimit
	}
	probe := limit + 1
	logs, err := r.queryLogs(st, filter, probe)
	if err != nil {
		return logstore.Result{}, err
	}
	res := logstore.Result{Entries: make([]logstore.Entry, 0, limit)}
	for _, l := range logs {
		res.Entries = append(res.Entries, vlToEntry(l))
	}
	if len(res.Entries) > limit {
		res.Entries = res.Entries[:limit]
		res.Truncated = true
	}
	if filter.WithTotal {
		total, capped, err := r.countTotal(st, filter)
		if err != nil {
			return logstore.Result{}, err
		}
		res.Total, res.TotalCapped = total, capped
	}
	return res, nil
}

// queryLogs runs one page query. offset pagination is not supported; the
// cursor form (older-than-keyset) is expressed as a time bound in the
// caller's filter.
func (r *Reader) queryLogs(st searchState, f logstore.Filter, limit int) ([]vlLog, error) {
	params := url.Values{}
	params.Set("query", st.composeQuery())
	params.Set("limit", strconv.Itoa(limit))
	params.Set("sort_direction", "desc")
	if f.FromMS > 0 {
		params.Set("start", vlTime(f.FromMS))
	}
	if f.ToMS > 0 {
		// SQLite's ToMS is inclusive; VictoriaLogs' end is exclusive.
		params.Set("end", vlTime(f.ToMS+1))
	}
	if f.CursorTS > 0 {
		params.Set("end", vlTime(f.CursorTS)) // rows strictly older than the cursor
	}
	return r.doQuery(params)
}

// countTotal answers WithTotal through a stats pipe, bounded by
// logstore.TotalCap like the SQLite path (which stops counting at the cap
// rather than counting everything).
func (r *Reader) countTotal(st searchState, f logstore.Filter) (int64, bool, error) {
	params := url.Values{}
	params.Set("query", st.composeQuery()+" | stats count() as total")
	if f.FromMS > 0 {
		params.Set("start", vlTime(f.FromMS))
	}
	if f.ToMS > 0 {
		params.Set("end", vlTime(f.ToMS+1))
	}
	if f.CursorTS > 0 {
		params.Set("end", vlTime(f.CursorTS))
	}
	logs, err := r.doQuery(params)
	if err != nil {
		return 0, false, err
	}
	for _, l := range logs {
		if s, ok := l["total"]; ok {
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				return 0, false, fmt.Errorf("parse total %q: %w", s, err)
			}
			if n >= logstore.TotalCap {
				return logstore.TotalCap, true, nil
			}
			return n, false, nil
		}
	}
	return 0, false, nil
}

// Groups counts rows per value of one field through the stats pipe
// (`| stats by (field) count() as n`), the same aggregation the console's
// grouped view reads on the SQLite form. The '(none)' key matches the
// SQLite form's COALESCE for rows without the field.
func (r *Reader) Groups(filter logstore.Filter, by string, limit int) ([]logstore.GroupCount, error) {
	switch by {
	case "instance", "node", "level", "source":
	default:
		return nil, fmt.Errorf("group by %q is not one of instance, node, level, source", by)
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > logstore.MaxLimit {
		limit = logstore.MaxLimit
	}
	st, err := buildState(filter)
	if err != nil {
		return nil, err
	}
	params := url.Values{}
	params.Set("query", st.composeQuery()+fmt.Sprintf(" | stats by (%s) count() as n", by))
	if filter.FromMS > 0 {
		params.Set("start", vlTime(filter.FromMS))
	}
	if filter.ToMS > 0 {
		params.Set("end", vlTime(filter.ToMS+1))
	}
	logs, err := r.doQuery(params)
	if err != nil {
		return nil, err
	}
	out := make([]logstore.GroupCount, 0, len(logs))
	for _, l := range logs {
		key := l[by]
		if key == "" {
			key = "(none)"
		}
		n, err := strconv.ParseInt(l["n"], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("parse count %q: %w", l["n"], err)
		}
		out = append(out, logstore.GroupCount{Key: key, Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Key < out[j].Key
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// vlTime renders unix milliseconds as the RFC3339 the API accepts.
func vlTime(ms int64) string {
	return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano)
}

// doQuery issues /select/logsql/query and decodes the stream+json lines.
func (r *Reader) doQuery(params url.Values) ([]vlLog, error) {
	r.mu.RLock()
	endpoint := r.endpoint
	headers := r.headers
	client := r.client
	r.mu.RUnlock()
	if endpoint == "" {
		return nil, ErrNotConfigured
	}
	u := endpoint + "/select/logsql/query?" + params.Encode()
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("victorialogs query: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out []vlLog
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var l vlLog
		if err := json.Unmarshal(line, &l); err != nil {
			return nil, fmt.Errorf("decode log line: %w", err)
		}
		out = append(out, l)
	}
	return out, sc.Err()
}

// vlToEntry maps a VictoriaLogs row back to a logstore.Entry. ID carries
// no meaning here (no rowid); zero keeps the JSON shape and the cursor
// contract honest — the combined store's SQLite half owns cursor IDs.
func vlToEntry(l vlLog) logstore.Entry {
	e := logstore.Entry{
		Instance: l["instance"],
		Node:     l["node"],
		Level:    l["level"],
		Source:   l["source"],
		Line:     l["_msg"],
	}
	if t, ok := l["_time"]; ok {
		if parsed, err := time.Parse(time.RFC3339Nano, t); err == nil {
			e.TimeMS = parsed.UnixMilli()
		}
	}
	return e
}
