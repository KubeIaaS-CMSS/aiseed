package tsdbvm

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"aiseed.ai/aiseed/internal/server/tsdb"
)

// atomicCounter is a uint64 counter with a small surface — the exposition
// reads them, the writer increments them.
type atomicCounter struct{ v atomic.Uint64 }

func (c *atomicCounter) Add(n uint64) { c.v.Add(n) }
func (c *atomicCounter) Load() uint64 { return c.v.Load() }

// Write retry policy. A VictoriaMetrics refusal that will not improve on a
// retry (a malformed payload) must not be retried into the spool: it would
// occupy space forever. The knobs are vars so tests can shorten the wait.
var (
	writeRetries  = 3
	writeBackoff  = time.Second
	maxRetryAfter = 30 * time.Second
)

const (
	maxReplyBytes   = 64 << 10
	importPath      = "/api/v1/import"
	defaultSpoolMax = 2 << 30 // 2 GiB
)

// vmLine is one JSON line of VictoriaMetrics' import format: one line per
// time series, __name__ carrying the metric name among the labels, values
// and timestamps of equal length in milliseconds. It is also export's answer
// shape, so the same struct serves both directions.
type vmLine struct {
	Metric     map[string]string `json:"metric"`
	Values     []float64         `json:"values"`
	Timestamps []int64           `json:"timestamps"`
}

// errRetryable marks a failure worth trying again: VM could not be reached,
// or said it is overloaded or unavailable.
type errRetryable struct {
	err   error
	after time.Duration // VM's Retry-After, 0 when none
}

func (e *errRetryable) Error() string { return e.err.Error() }
func (e *errRetryable) Unwrap() error { return e.err }

// WriteBatch implements tsdb.Store: every sample is sent to VM's import
// endpoint. Failures are retried, then parked in the spool for replay, and
// only dropped (counted) when the spool itself is full — VM is the only
// store, so an undelivered batch is lost data, not a lost copy (ADR 0085
// decision 5).
//
// WriteBatch does not block ingest on VM's availability: a batch that cannot
// be delivered now is spooled and replayed by the background loop.
func (s *Store) WriteBatch(samples []tsdb.Sample) error {
	if len(samples) == 0 {
		return nil
	}
	endpoint, headers := s.configured()
	if endpoint == "" {
		return ErrNotConfigured
	}
	body, err := encodeLines(samples)
	if err != nil {
		// Encoding a well-typed Sample cannot fail; if it does, the batch is
		// malformed and retrying it would only waste spool space.
		s.dropped.Add(uint64(len(samples)))
		return fmt.Errorf("tsdbvm: encode %d samples: %w", len(samples), err)
	}
	deliverErr := s.deliver(endpoint, headers, body)
	if deliverErr == nil {
		s.forwarded.Add(uint64(len(samples)))
		return nil
	}
	if !isRetryable(deliverErr) {
		// A permanent refusal (4xx other than 429): the spool cannot help.
		s.dropped.Add(uint64(len(samples)))
		return fmt.Errorf("tsdbvm: import %d samples: %w", len(samples), deliverErr)
	}
	err = deliverErr
	// Retryable but unresolved: park it, or count the loss when there is no
	// room. The spool replays in order, so replaying older data before newer
	// keeps a series' last-write-wins semantics sane.
	if s.spool != nil {
		if perr := s.spool.park(body, len(samples)); perr == nil {
			s.spooled.Add(uint64(len(samples)))
			return nil
		} else if errors.Is(perr, errSpoolFull) {
			s.spoolDropped.Add(uint64(len(samples)))
			s.dropped.Add(uint64(len(samples)))
			return fmt.Errorf("tsdbvm: spool full, %d samples dropped: %w", len(samples), perr)
		} else {
			err = perr
		}
	}
	s.dropped.Add(uint64(len(samples)))
	return fmt.Errorf("tsdbvm: import %d samples: %w", len(samples), err)
}

// deliver posts one encoded payload, retrying retryable failures with
// backoff (honouring VM's Retry-After). A Close cancels the remaining
// backoff at once: the batch then takes the spool path above, and shutdown
// never waits on VM's availability.
func (s *Store) deliver(endpoint string, headers map[string]string, payload []byte) error {
	url := endpoint + importPath
	wait := writeBackoff
	var last error
	for attempt := 0; attempt <= writeRetries; attempt++ {
		err := s.post(context.Background(), url, headers, payload)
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
		case <-s.stop:
			s.retried.Add(1)
			return last
		case <-time.After(pause):
		}
		s.retried.Add(1)
	}
	return last
}

// post sends one gzipped import request; a 2xx means the whole batch was
// accepted, 429/502/503/504 and a failed connection are retryable, anything
// else is final. ctx is bounded by the store's request timeout; the
// test-send path passes the API caller's context instead.
func (s *Store) post(ctx context.Context, url string, headers map[string]string, payload []byte) error {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(payload); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.opts.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, &buf)
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	resp, err := s.client.Do(req)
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
		return &errRetryable{err: fmt.Errorf("victoriametrics answered %d: %s", resp.StatusCode, trimBody(reply)), after: retryAfter(resp.Header.Get("Retry-After"))}
	default:
		return fmt.Errorf("victoriametrics answered %d: %s", resp.StatusCode, trimBody(reply))
	}
}

func isRetryable(err error) bool {
	var retry *errRetryable
	return errors.As(err, &retry)
}

// retryAfter reads a Retry-After of delay seconds; a date or garbage is none.
func retryAfter(v string) time.Duration {
	secs, err := strconv.Atoi(v)
	if err != nil || secs <= 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}

func trimBody(b []byte) string {
	s := string(b)
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// encodeLines converts samples to VM JSON lines, one line per sample: the
// metric name moves into the metric map's __name__, the labels join it there,
// and the value and timestamp become one-element arrays.
func encodeLines(samples []tsdb.Sample) ([]byte, error) {
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	for _, sm := range samples {
		metric := make(map[string]string, len(sm.Labels)+1)
		metric["__name__"] = sm.Metric
		for k, v := range sm.Labels {
			metric[k] = v
		}
		if err := enc.Encode(vmLine{Metric: metric, Values: []float64{sm.Value}, Timestamps: []int64{sm.TimeMS}}); err != nil {
			return nil, err
		}
	}
	return []byte(buf.String()), nil
}

// WriteStatus is what the store's write side did since the process started.
type WriteStatus struct {
	// Forwarded counts samples VM accepted directly; Retried the retry
	// attempts; Spooled samples parked for replay; Replayed samples the
	// spool delivered later; SpoolDropped samples lost because the spool was
	// full; Dropped samples lost outright (permanent refusal, no spool).
	Forwarded, Retried, Spooled, Replayed, SpoolDropped, Dropped uint64
	// SpoolBytes is the spool's current on-disk size, SpoolFiles its file
	// count.
	SpoolBytes, SpoolFiles int64
	// Degraded is true when unwritten data is waiting in the spool.
	Degraded bool
}

// WriteStats reports the write side's counters and spool state for the
// settings page and /metrics.
func (s *Store) WriteStats() WriteStatus {
	st := WriteStatus{
		Forwarded: s.forwarded.Load(), Retried: s.retried.Load(),
		Spooled: s.spooled.Load(), Replayed: s.replayed.Load(),
		SpoolDropped: s.spoolDropped.Load(), Dropped: s.dropped.Load(),
	}
	if s.spool != nil {
		st.SpoolBytes, st.SpoolFiles = s.spool.size()
		st.Degraded = st.SpoolFiles > 0
	}
	return st
}

// Samples exposes the write counters and spool state for /metrics, the way
// the request store exposes its ingest counters: a dropping writer is a data
// loss nothing else would notice.
func (s *Store) Samples() func() []tsdb.Sample {
	return func() []tsdb.Sample {
		st := s.WriteStats()
		tms := time.Now().UnixMilli()
		labels := map[string]string{"node": "server"}
		value := func(metric string, v float64) tsdb.Sample {
			return tsdb.Sample{Metric: "aiseed_metrics_" + metric, Labels: labels, Value: v, TimeMS: tms}
		}
		return []tsdb.Sample{
			value("write_forwarded_total", float64(st.Forwarded)),
			value("write_retried_total", float64(st.Retried)),
			value("write_spooled_total", float64(st.Spooled)),
			value("write_replayed_total", float64(st.Replayed)),
			value("write_spool_dropped_total", float64(st.SpoolDropped)),
			value("write_dropped_total", float64(st.Dropped)),
			value("spool_bytes", float64(st.SpoolBytes)),
		}
	}
}

// Retain is a no-op: retention belongs to the VM deployment's
// -retentionPeriod, not to a reader (ADR 0085 decision 3).
func (s *Store) Retain(context.Context, int64) error { return nil }

// Close stops the replay loop and waits briefly for an in-flight delivery,
// cancelling any write-side retry backoff first.
func (s *Store) Close() error {
	s.StopRetries()
	if s.spool != nil {
		s.spool.stop()
	}
	return nil
}

// StopRetries cancels the write side's retry backoff: a batch that cannot
// be delivered now takes the spool at once. Shutdown calls it before
// waiting for the ingest loop's final drain, so the drain never waits on
// VM's availability (ADR 0085 decision 5).
func (s *Store) StopRetries() { s.stopOnce.Do(func() { close(s.stop) }) }
