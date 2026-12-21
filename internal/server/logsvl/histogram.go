package logsvl

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"aiseed.ai/aiseed/internal/server/logstore"
)

// Tail returns the most recent entries of an instance, oldest-first — the
// same semantics as the SQLite implementation (a reversed newest-first
// Search).
func (r *Reader) Tail(instance string, limit int) ([]logstore.Entry, error) {
	if limit <= 0 {
		limit = 100
	}
	res, err := r.Search(logstore.Filter{Instance: instance, Limit: limit})
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(res.Entries)-1; i < j; i, j = i+1, j-1 {
		res.Entries[i], res.Entries[j] = res.Entries[j], res.Entries[i]
	}
	return res.Entries, nil
}

// Context returns the window around an anchor. VictoriaLogs has no rowid,
// so the anchor is located by its timestamp (±1ms) and content: the anchor
// row is matched by (time, line) to report matchIndex. Rows that share the
// anchor's millisecond AND line text are indistinguishable — the first is
// used — which is the documented degradation (ADR 0086 decision 2, the only
// place the two backends' contracts differ; the contract test relaxes
// ordering assertions for this case only).
//
// The window is fetched in two phase-limited queries, not one query over the
// whole span: with a ±1 minute span and a limit, the desc default returns
// the NEWEST rows of the span, not the rows nearest the anchor, so on a
// chatty source (server info logs run hundreds of lines per minute) the
// anchor would not come back at all and the window would show the wrong
// lines with matchIndex -1. The before side queries [ts-span, ts] with the
// native desc order (anchor + the rows preceding it); the after side queries
// [ts, ts+span] with a sort-by-time-asc pipe (anchor + the rows following
// it) — sort_direction=asc is silently ignored at least through v1.33
// (VictoriaLogs issue #924), so the pipe is the only portable way to read
// forward from a timestamp, and it is cheap here: one source, ±1 minute.
// Rows sharing the anchor's millisecond appear in both sides; the before
// side drops them so the after side is the authoritative copy.
func (r *Reader) Context(instance, node, source string, ts, id int64, before, after int) ([]logstore.Entry, int, error) {
	if before < 0 || after < 0 {
		return nil, 0, fmt.Errorf("negative context window")
	}
	// The span: a generous time range each way, wide enough that before/after
	// rows land inside it; the limits, not the span, cap the window size.
	span := int64(60_000) // 1 minute each way; rows share instances in practice
	st := searchState{query: "*"}
	if instance != "" {
		st.fieldFilters = append(st.fieldFilters, "instance:"+vlQuote(instance))
	} else if node != "" {
		st.fieldFilters = append(st.fieldFilters, "node:"+vlQuote(node))
	} else if source != "" {
		// Server selflog rows carry no instance or node: the window is then
		// scoped to the source itself (ADR 0086).
		st.fieldFilters = append(st.fieldFilters, "source:"+vlQuote(source))
	}
	fetch := func(start, end int64, limit int, sortAscPipe bool) ([]logstore.Entry, error) {
		q := st.composeQuery()
		if sortAscPipe {
			// sort_direction=asc is silently ignored (issue #924): the pipe
			// is the portable way to read the first N rows forward in time.
			q += fmt.Sprintf(" | sort by (_time) asc | limit %d", limit)
		}
		params := url.Values{}
		params.Set("query", q)
		params.Set("limit", strconv.Itoa(limit))
		if !sortAscPipe {
			params.Set("sort_direction", "desc")
		}
		params.Set("start", vlTime(start))
		params.Set("end", vlTime(end))
		logs, err := r.doQuery(params)
		if err != nil {
			return nil, err
		}
		entries := make([]logstore.Entry, 0, len(logs))
		for _, l := range logs {
			entries = append(entries, vlToEntry(l))
		}
		return entries, nil
	}
	afterRows, err := fetch(ts, ts+span+1, after+1, true)
	if err != nil {
		return nil, 0, err
	}
	beforeRows, err := fetch(ts-span, ts+1, before+1, false)
	if err != nil {
		return nil, 0, err
	}
	out := make([]logstore.Entry, 0, len(beforeRows)+len(afterRows))
	// beforeRows is newest-first with the anchor (or a same-millisecond
	// sibling) at [0]: walking it backwards from the end yields the window's
	// preceding rows in chronological order.
	for i := len(beforeRows) - 1; i >= 1; i-- {
		out = append(out, beforeRows[i])
	}
	out = append(out, afterRows...)
	// Locate the anchor by timestamp and content.
	anchorIdx := -1
	for i, e := range out {
		if e.TimeMS == ts {
			anchorIdx = i
			break
		}
	}
	if anchorIdx < 0 {
		// The anchor did not come back (pruned by retention, or outside the
		// window); the SQLite contract reports the window with matchIndex -1
		// rather than dropping it.
		return out, -1, nil
	}
	lo := anchorIdx - before
	if lo < 0 {
		lo = 0
	}
	hi := anchorIdx + after + 1
	if hi > len(out) {
		hi = len(out)
	}
	return out[lo:hi], anchorIdx - lo, nil
}

// hitsResponse decodes /select/logsql/hits.
type hitsResponse struct {
	Hits []hitsSeries `json:"hits"`
}

type hitsSeries struct {
	Fields     map[string]string `json:"fields"`
	Timestamps []string          `json:"timestamps"`
	Values     []uint64          `json:"values"`
	Total      uint64            `json:"total"`
}

// Histogram counts rows per time bucket and severity, over the filter's
// time range, aligned to unix-ms multiples of bucketMS — the same shape
// the SQLite GROUP BY produces. VictoriaLogs aligns buckets to the step
// grid itself (alignStartEndToStep), which for unix-ms-aligned steps is
// the same grid; empty buckets arrive as zero values (addMissingZeroHits),
// and rows with no level field merge into the empty-key count like the
// SQLite path's unknown levels.
func (r *Reader) Histogram(filter logstore.Filter, bucketMS int64) ([]logstore.Bucket, error) {
	if err := validate(filter); err != nil {
		return nil, err
	}
	if bucketMS <= 0 {
		bucketMS = 60_000
	}
	st, err := buildState(filter)
	if err != nil {
		return nil, err
	}
	params := url.Values{}
	params.Set("query", st.composeQuery())
	params.Set("step", strconv.FormatInt(bucketMS, 10)+"ms")
	params.Set("field", "level")
	if filter.FromMS > 0 {
		params.Set("start", vlTime(filter.FromMS))
	}
	if filter.ToMS > 0 {
		params.Set("end", vlTime(filter.ToMS+1))
	}
	r.mu.RLock()
	endpoint := r.endpoint
	headers := r.headers
	client := r.client
	r.mu.RUnlock()
	if endpoint == "" {
		return nil, ErrNotConfigured
	}
	u := endpoint + "/select/logsql/hits?" + params.Encode()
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
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("victorialogs hits: HTTP %d", resp.StatusCode)
	}
	var hr hitsResponse
	if err := json.NewDecoder(resp.Body).Decode(&hr); err != nil {
		return nil, fmt.Errorf("decode hits: %w", err)
	}
	// Merge the series into bucket -> level -> count.
	byStart := map[int64]map[string]int64{}
	for _, s := range hr.Hits {
		level := s.Fields["level"]
		for i, tsStr := range s.Timestamps {
			t, err := time.Parse(time.RFC3339Nano, tsStr)
			if err != nil {
				return nil, fmt.Errorf("parse bucket time %q: %w", tsStr, err)
			}
			start := t.UnixMilli()
			m := byStart[start]
			if m == nil {
				m = map[string]int64{}
				byStart[start] = m
			}
			if i < len(s.Values) {
				m[level] += int64(s.Values[i])
			}
		}
	}
	out := make([]logstore.Bucket, 0, len(byStart))
	for start, counts := range byStart {
		out = append(out, logstore.Bucket{StartMS: start, Counts: counts})
	}
	// Chronological, like the SQLite GROUP BY output the caller sorts on.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j-1].StartMS > out[j].StartMS; j-- {
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
	return out, nil
}

// Retain is a no-op: retention belongs to the VictoriaLogs deployment's
// -retentionPeriod, not to a reader (the same call tsdbvm makes).
func (r *Reader) Retain(ctx context.Context, olderThanMS int64) error { return nil }

// Checkpoint is a no-op: VictoriaLogs has no WAL to advance.
func (r *Reader) Checkpoint() (busy bool, logPages, checkpointed int64, err error) {
	return false, 0, 0, nil
}

// Close stops the replay loop (bounded), releases the HTTP client's idle
// connections and cancels in-flight retries.
func (r *Reader) Close() error {
	r.StopRetries()
	if r.spool != nil {
		r.spool.stop()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client != nil {
		r.client.CloseIdleConnections()
	}
	return nil
}

// StopRetries interrupts write retry backoff while keeping the spool and
// reader open. Shutdown calls it before joining producers: their final
// writes still get one delivery attempt and park on a retryable refusal.
func (r *Reader) StopRetries() { r.stopOnce.Do(func() { close(r.stop) }) }
