package logsvl

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"aiseed.ai/aiseed/internal/server/logstore"
)

// atomicCounter is a uint64 counter with a small surface — the status API
// reads them, the writer increments them.
type atomicCounter struct{ v atomic.Uint64 }

func (c *atomicCounter) Add(n uint64) { c.v.Add(n) }
func (c *atomicCounter) Load() uint64 { return c.v.Load() }

// Write retry policy. A VictoriaLogs refusal that will not improve on a
// retry (a malformed payload) must not be parked in the spool: it would
// occupy space forever (the same policy tsdbvm keeps for metrics).
const (
	writeRetries    = 3
	maxRetryAfter   = 30 * time.Second
	maxReplyBytes   = 64 << 10
	insertPath      = "/insert/jsonline"
	defaultSpoolMax = 2 << 30 // 2 GiB
)

// writeBackoff and replayEvery are vars, not consts, so the spool tests can
// compress the retry/replay timings — the production waits would make them
// take minutes for nothing. The same knobs tsdbvm exposes for metrics.
var (
	writeBackoff = time.Second
	replayEvery  = 15 * time.Second
)

// errRetryable marks a failure worth trying again: VL could not be reached,
// or said it is overloaded or unavailable.
type errRetryable struct {
	err   error
	after time.Duration // VL's Retry-After, 0 when none
}

func (e *errRetryable) Error() string { return e.err.Error() }
func (e *errRetryable) Unwrap() error { return e.err }

// Append implements logstore.Store: entries go to VictoriaLogs' jsonline
// endpoint. Failures are retried, then parked in the spool for replay, and
// only dropped (counted) when the spool itself is full — VL is the only log
// store, so an undelivered batch is lost data, not a lost copy (ADR 0086,
// the same model tsdbvm gives metrics).
//
// Append does not block ingest on VL's availability: a batch that cannot be
// delivered now is parked and replayed by the background loop.
func (r *Reader) Append(entries []logstore.Entry) error {
	if len(entries) == 0 {
		return nil
	}
	endpoint, headers := r.current()
	if endpoint == "" {
		return ErrNotConfigured
	}
	payload := encodeBatch(entries)
	if payload == nil {
		// Malformed beyond encoding: retrying cannot help.
		r.dropped.Add(uint64(len(entries)))
		return fmt.Errorf("logsvl: encode %d entries: invalid", len(entries))
	}
	deliverErr := r.deliver(endpoint, headers, payload)
	if deliverErr == nil {
		r.appended.Add(uint64(len(entries)))
		return nil
	}
	if !isRetryable(deliverErr) {
		// A permanent refusal (4xx other than 429): the spool cannot help.
		r.dropped.Add(uint64(len(entries)))
		return fmt.Errorf("logsvl: insert %d entries: %w", len(entries), deliverErr)
	}
	err := deliverErr
	if r.spool != nil {
		if perr := r.spool.park(payload, len(entries)); perr == nil {
			r.spooled.Add(uint64(len(entries)))
			return nil
		} else if errors.Is(perr, errSpoolFull) {
			r.spoolDropped.Add(uint64(len(entries)))
			r.dropped.Add(uint64(len(entries)))
			return fmt.Errorf("logsvl: spool full, %d entries dropped: %w", len(entries), perr)
		} else {
			err = perr
		}
	}
	r.dropped.Add(uint64(len(entries)))
	return fmt.Errorf("logsvl: insert %d entries: %w", len(entries), err)
}

// deliver posts one encoded payload, retrying retryable failures with
// backoff (honouring VL's Retry-After). StopRetries cancels the remaining
// backoff at once: the batch then takes the spool path above, and shutdown
// never waits on VL's availability.
func (r *Reader) deliver(endpoint string, headers map[string]string, payload []byte) error {
	url := endpoint + insertPath
	wait := writeBackoff
	var last error
	for attempt := 0; attempt <= writeRetries; attempt++ {
		err := r.post(context.Background(), url, headers, payload)
		if err == nil {
			return nil
		}
		last = err
		if !isRetryable(err) {
			return err
		}
		if attempt == writeRetries {
			break
		}
		pause := wait
		var retry *errRetryable
		if errors.As(err, &retry) && retry.after > 0 {
			pause = min(retry.after, maxRetryAfter)
		}
		wait *= 2
		select {
		case <-r.stop:
			return last
		case <-time.After(pause):
		}
	}
	return last
}

// post sends one gzipped jsonline request; a 2xx means the whole batch was
// accepted (VL parses lines independently and rejects the whole request on
// a bad line), 429/502/503/504 and a failed connection are retryable,
// anything else is final.
func (r *Reader) post(ctx context.Context, url string, headers map[string]string, payload []byte) error {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(payload); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, r.client.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, &buf)
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/stream+json")
	req.Header.Set("Content-Encoding", "gzip")
	resp, err := r.client.Do(req)
	if err != nil {
		return &errRetryable{err: fmt.Errorf("post %s: %w", url, err)}
	}
	defer resp.Body.Close()
	reply, _ := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusTooManyRequests, resp.StatusCode == http.StatusBadGateway,
		resp.StatusCode == http.StatusServiceUnavailable, resp.StatusCode == http.StatusGatewayTimeout:
		return &errRetryable{err: fmt.Errorf("victorialogs answered %d: %s", resp.StatusCode, trimBody(reply)), after: retryAfter(resp.Header.Get("Retry-After"))}
	default:
		return fmt.Errorf("victorialogs answered %d: %s", resp.StatusCode, trimBody(reply))
	}
}

func isRetryable(err error) bool {
	var retry *errRetryable
	return errors.As(err, &retry)
}

func retryAfter(v string) time.Duration {
	if v == "" {
		return 0
	}
	if d, err := time.ParseDuration(v + "s"); err == nil && d > 0 {
		return min(d, maxRetryAfter)
	}
	if n, err := time.ParseDuration(v); err == nil && n > 0 {
		return min(n, maxRetryAfter)
	}
	return 0
}

func trimBody(b []byte) string {
	s := string(b)
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}

// WriteStatus is the write side's counters and spool state, the status API's
// shape (mirroring tsdbvm's WriteStats for the settings card).
type WriteStatus struct {
	Appended     uint64 `json:"appended"`
	Spooled      uint64 `json:"spooled"`
	Replayed     uint64 `json:"replayed"`
	Dropped      uint64 `json:"dropped"`
	SpoolDropped uint64 `json:"spool_dropped"`
	SpoolBytes   int64  `json:"spool_bytes"`
	SpoolFiles   int64  `json:"spool_files"`
	Degraded     bool   `json:"degraded"`
}

// WriteStats reports the write counters and the spool's size. Degraded is
// true while the spool holds files (VL has undelivered batches) — the UI
// shows it as the storage's warning state.
func (r *Reader) WriteStats() WriteStatus {
	st := WriteStatus{
		Appended:     r.appended.Load(),
		Spooled:      r.spooled.Load(),
		Replayed:     r.replayed.Load(),
		Dropped:      r.dropped.Load(),
		SpoolDropped: r.spoolDropped.Load(),
	}
	if r.spool != nil {
		st.SpoolBytes, st.SpoolFiles = r.spool.size()
	}
	st.Degraded = st.SpoolFiles > 0
	return st
}

// encodeBatch renders entries as jsonline rows (one JSON object per line),
// the format Append posts and the spool parks. A nil return means an entry
// could not be encoded at all (impossible for well-typed entries; the caller
// counts the loss).
func encodeBatch(entries []logstore.Entry) []byte {
	var buf bytes.Buffer
	for _, e := range entries {
		buf.WriteString(`{"_msg":`)
		appendJSONString(&buf, e.Line)
		buf.WriteString(`,"_time":"`)
		buf.WriteString(time.UnixMilli(e.TimeMS).UTC().Format(time.RFC3339Nano))
		buf.WriteString(`"`)
		if e.Instance != "" {
			buf.WriteString(`,"instance":`)
			appendJSONString(&buf, e.Instance)
		}
		if e.Node != "" {
			buf.WriteString(`,"node":`)
			appendJSONString(&buf, e.Node)
		}
		if e.Level != "" {
			buf.WriteString(`,"level":`)
			appendJSONString(&buf, e.Level)
		}
		source := e.Source
		if source == "" {
			source = logstore.SourceInstance
		}
		buf.WriteString(`,"source":`)
		appendJSONString(&buf, source)
		buf.WriteString("}\n")
	}
	return buf.Bytes()
}

// appendJSONString writes s as a JSON string literal without importing
// encoding/json for the hot ingest path (hand-rolled encoding keeps the
// allocation profile the SQLite path had).
func appendJSONString(buf *bytes.Buffer, s string) {
	buf.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\\':
			buf.WriteByte('\\')
			buf.WriteByte(c)
		case c == '\n':
			buf.WriteString(`\n`)
		case c == '\r':
			buf.WriteString(`\r`)
		case c == '\t':
			buf.WriteString(`\t`)
		case c < 0x20:
			fmt.Fprintf(buf, `\u%04x`, c)
		default:
			buf.WriteByte(c)
		}
	}
	buf.WriteByte('"')
}
