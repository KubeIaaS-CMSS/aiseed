// Package logsvl is the logstore.Store backed by VictoriaLogs (ADR 0086):
// VictoriaLogs is THE log store — logs have one home, no SQLite fallback
// form, no shadow comparison. Reads and writes both go here, which is the
// deliberate difference from the metrics side (ADR 0085's three-form
// switch): the log schema (flat fields, no rowid cursor) does not survive a
// dual-write, so the transition is a one-way flip taken after the contract
// tests pass, not a deployment form negotiated per request.
//
// The endpoint, auth headers and private-host approval come from settings
// (ADR 0084's storage pattern), never from this package's callers.
//
// Entry fields map to flat VictoriaLogs fields: instance, node, level and
// source are their own fields (not the _stream group — its {k=v} literal form
// drops whole lines on the smallest mismatch, and its cardinality is
// unbounded), Line is _msg and TimeMS is _time.
package logsvl

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"aiseed.ai/aiseed/internal/server/outbound"
)

// Options are the construction-time values; the endpoint is supplied through
// Configure so a settings change can retarget the reader without a restart.
type Options struct {
	// HTTP client timeout per query. Zero means 10s.
	Timeout time.Duration
	// ReadPrivateHosts feeds the SSRF allow list the same way the
	// forwarder's Options does; nil means no allow-list reader.
	ReadPrivateHosts func() []string
}

// Reader answers logstore.Store queries from VictoriaLogs. The zero value
// is not usable; call New. Write failures are retried, then parked in an
// on-disk spool and replayed by a background loop — VL is the only log
// store (ADR 0086), so the spool is lost-data protection, not mirror
// protection; the same reliability model tsdbvm gives metrics (ADR 0085
// decision 5).
type Reader struct {
	mu        sync.RWMutex
	endpoint  string // base, e.g. http://vlogs:9428
	headers   map[string]string
	transport *outbound.SafeTransport
	client    *http.Client

	// spoolDir is where undelivered batches park; empty disables parking
	// (the plain in-memory read-only shape tests use).
	spoolDir string

	spool    *logSpool
	stop     chan struct{}
	stopOnce sync.Once

	appended, spooled, replayed, dropped, spoolDropped atomicCounter
}

// newReader is the shared constructor: transport and client; the spool is
// attached by NewWithSpool only.
func newReader(opts Options, spoolDir string) *Reader {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	// Route: always direct. The log reader has no proxy of its own (unlike
	// AI services, ADR 0085's reader shape); Transport(nil) would leave the
	// route reader nil and panic per request, so a fixed direct route is
	// supplied instead. The private-host allow list still applies when set.
	var tr *outbound.SafeTransport
	if opts.ReadPrivateHosts != nil {
		tr = outbound.TransportWithRoute(func() (outbound.Route, error) {
			return outbound.Route{Direct: true}, nil
		}, opts.ReadPrivateHosts)
	} else {
		tr = outbound.TransportWithRoute(func() (outbound.Route, error) {
			return outbound.Route{Direct: true}, nil
		}, nil)
	}
	return &Reader{
		transport: tr,
		client:    &http.Client{Transport: tr, Timeout: timeout},
		stop:      make(chan struct{}),
		spoolDir:  spoolDir,
	}
}

// New constructs a read-only Reader (no spool). Configure it before the
// first query; until then every query returns ErrNotConfigured.
func New(opts Options) *Reader {
	return newReader(opts, "")
}

// NewWithSpool is New plus the write reliability path: undelivered batches
// park under dir (bounded by maxSpoolBytes; 0 means the 2 GiB default) and
// a background loop replays them. The ingest assembly uses this form —
// VictoriaLogs is the only log store, so an undelivered batch is lost
// data, and the spool is its safety net (ADR 0086, mirroring tsdbvm).
func NewWithSpool(opts Options, dir string, maxSpoolBytes int64) *Reader {
	r := newReader(opts, dir)
	if dir != "" {
		r.spool = newLogSpool(dir, maxSpoolBytes)
		r.spool.startReplay(func(payload []byte) error {
			endpoint, headers := r.current()
			if endpoint == "" {
				return ErrNotConfigured
			}
			return r.post(context.Background(), endpoint+insertPath, headers, payload)
		}, func(rows uint64) {
			r.replayed.Add(rows)
		}, replayEvery)
	}
	return r
}

// ErrNotConfigured is returned by queries when no endpoint is configured.
var ErrNotConfigured = fmt.Errorf("logsvl: no VictoriaLogs endpoint configured")

// Configure points the reader at an endpoint. An empty endpoint
// disables the reader (queries return ErrNotConfigured). A change wakes the
// spool's replay loop: a repaired endpoint drains parked batches at once
// instead of on the next park or 15s tick — the settings hot-switch needs
// this (ADR 0086, mirroring tsdbvm's Configure).
func (r *Reader) Configure(endpoint string, headers map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if endpoint == "" {
		r.endpoint = ""
		r.headers = nil
	} else {
		if _, err := parseEndpoint(endpoint); err != nil {
			return err
		}
		r.endpoint = endpoint
		r.headers = headers
	}
	if r.spool != nil {
		r.spool.wakeNow()
	}
	return nil
}

// current returns the configured endpoint and headers for one request.
// NewWithSpool's replay loop uses it so a settings change retargets both the
// live writes and the pending replays.
func (r *Reader) current() (string, map[string]string) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.endpoint, r.headers
}

// parseEndpoint normalizes and validates the base URL.
func parseEndpoint(endpoint string) (string, error) {
	if endpoint == "" {
		return "", fmt.Errorf("empty endpoint")
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("parse endpoint: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("endpoint scheme must be http or https, got %q", u.Scheme)
	}
	return strings.TrimSuffix(endpoint, "/"), nil
}
