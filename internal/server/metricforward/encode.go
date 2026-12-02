package metricforward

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
	"time"

	"aiseed.ai/aiseed/internal/server/tsdb"
)

// maxReplyBytes bounds how much of VM's reply is read.
const maxReplyBytes = 64 << 10

// errRetryable marks a failure worth trying again: VM could not be reached,
// or said it is overloaded or unavailable.
type errRetryable struct {
	err   error
	after time.Duration // VM's Retry-After, 0 when none
}

func (e *errRetryable) Error() string { return e.err.Error() }
func (e *errRetryable) Unwrap() error { return e.err }

// vmLine is one JSON line of VictoriaMetrics' import format
// (https://docs.victoriametrics.com/url-examples/): one line per time
// series, __name__ carrying the metric name among the labels, values and
// timestamps of equal length and in milliseconds.
type vmLine struct {
	Metric     map[string]string `json:"metric"`
	Values     []float64         `json:"values"`
	Timestamps []int64           `json:"timestamps"`
}

// encodeLines converts ingested samples to VM JSON lines, one line per
// sample: the metric name moves into the metric map's __name__, the labels
// join it there, and the value and timestamp become one-element arrays.
func encodeLines(batches [][]tsdb.Sample) ([]byte, error) {
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	for _, batch := range batches {
		for _, s := range batch {
			metric := make(map[string]string, len(s.Labels)+1)
			metric["__name__"] = s.Metric
			for k, v := range s.Labels {
				metric[k] = v
			}
			if err := enc.Encode(vmLine{Metric: metric, Values: []float64{s.Value}, Timestamps: []int64{s.TimeMS}}); err != nil {
				return nil, err
			}
		}
	}
	return []byte(buf.String()), nil
}

// post sends one aggregated import request with the configuration of the
// moment, retrying what is retryable, and accounts the samples. A batch
// sent while forwarding is off is discarded: it was queued under a
// configuration the operator has since turned off.
func (f *Forwarder) post(ctx context.Context, batches [][]tsdb.Sample) {
	a := f.cfg.Load()
	if a == nil {
		return
	}
	n := uint64(0)
	for _, b := range batches {
		n += uint64(len(b))
	}
	body, err := encodeLines(batches)
	if err != nil {
		f.failed.Add(n)
		f.noteError("encode lines: " + err.Error())
		return
	}
	wait := f.opts.Backoff
	for attempt := 0; ; attempt++ {
		err := f.send(ctx, a, body)
		if err == nil {
			f.forwarded.Add(n)
			f.noteForward()
			return
		}
		var retry *errRetryable
		if !errors.As(err, &retry) || attempt >= f.opts.Retries || ctx.Err() != nil {
			f.failed.Add(n)
			f.noteError(err.Error())
			return
		}
		pause := wait
		if retry.after > 0 {
			pause = min(retry.after, f.opts.MaxRetryAfter)
		}
		wait *= 2
		select {
		case <-ctx.Done():
			f.failed.Add(n)
			f.noteError(err.Error())
			return
		case <-time.After(pause):
		}
	}
}

// send posts one gzipped import request; it touches no counters. A 2xx is
// the whole batch accepted; 429, 502, 503, 504 and a failed connection are
// retryable; anything else is final.
func (f *Forwarder) send(ctx context.Context, a *active, payload []byte) error {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(payload); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.url, &buf)
	if err != nil {
		return err
	}
	for k, v := range a.cfg.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	resp, err := f.opts.Client.Do(req)
	if err != nil {
		return &errRetryable{err: fmt.Errorf("post %s: %w", a.url, err)}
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

// retryAfter reads a Retry-After of delay seconds; a date or garbage is
// none.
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

// TestResult is what a test import did.
type TestResult struct {
	// URL is where the test lines were posted.
	URL string
}

// Test posts one test sample to cfg's endpoint with its headers, once,
// without retries, whether or not cfg is enabled, and says whether VM
// accepted it. It neither uses nor changes the forwarder's configuration
// or counters.
func (f *Forwarder) Test(ctx context.Context, cfg Config) (TestResult, error) {
	cfg.Enabled = true
	if err := cfg.Validate(); err != nil {
		return TestResult{}, err
	}
	u, _ := ImportURL(cfg.Endpoint)
	now := f.opts.Now()
	payload, err := encodeLines([][]tsdb.Sample{{
		{Metric: "aiseed_metricforward_test", Labels: map[string]string{"source": "aiseed"}, Value: 1, TimeMS: now.UnixMilli()},
	}})
	if err != nil {
		return TestResult{}, err
	}
	err = f.send(ctx, &active{cfg: cfg, url: u}, payload)
	return TestResult{URL: u}, err
}
