// Package metricforward mirrors every ingested metrics batch to a
// VictoriaMetrics instance: a second consumer of obsingest's onSamples
// callback (ADR 0084). The local metrics.db stays the primary store - the
// forwarder is a sidecar whose failures cost only the remote copy.
//
// Observe never blocks the ingest goroutine. A bounded queue of batches
// feeds one sender goroutine that encodes VM JSON lines and posts them;
// a full queue drops the batch and counts it, a VM that answers
// 429/502/503/504 or cannot be reached is retried a few times with
// backoff, anything else is dropped and reported in Status. The package is
// a leaf: it knows nothing of the store or the api; the app hands it
// batches and its configuration.
package metricforward

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/outbound"
	"aiseed.ai/aiseed/internal/server/tsdb"
)

// Config is where the batches go. It is the resolved form of the platform's
// metrics forward setting (store.MetricsForward): header values are in the
// clear here.
type Config struct {
	Enabled bool
	// Endpoint is the VictoriaMetrics address: a base URL
	// (http://vm:8428), to which /api/v1/import is added, or the full
	// import URL.
	Endpoint string
	// Headers go with every import request (an authorization token).
	Headers map[string]string
}

// reservedHeaders are set by the forwarder itself.
var reservedHeaders = map[string]bool{"content-type": true, "content-encoding": true, "content-length": true, "host": true}

// ImportURL validates an endpoint and returns the URL batches are posted
// to: the VictoriaMetrics JSON line import endpoint
// (https://docs.victoriametrics.com/url-examples/).
func ImportURL(endpoint string) (string, error) {
	raw := strings.TrimSpace(endpoint)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("endpoint must be an http(s) URL without credentials, query or fragment, like http://vm:8428")
	}
	path := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(path, "/api/v1/import") {
		path += "/api/v1/import"
	}
	u.Path = path
	return u.String(), nil
}

// ConfigError says which part of a configuration is wrong.
type ConfigError struct {
	// Field is "endpoint" or "header".
	Field string
	// Header names the header at fault (Field "header").
	Header string
	Msg    string
}

func (e *ConfigError) Error() string { return e.Msg }

// Validate reports what is wrong with a configuration (a *ConfigError). A
// disabled one may keep a half-written endpoint; its headers must still be
// valid, since they are stored.
func (c Config) Validate() error {
	for name, value := range c.Headers {
		switch {
		case !validHeaderName(name):
			return &ConfigError{Field: "header", Header: name, Msg: fmt.Sprintf("header name %q is not a valid HTTP header name", name)}
		case reservedHeaders[strings.ToLower(name)]:
			return &ConfigError{Field: "header", Header: name, Msg: fmt.Sprintf("header %q is set by the forwarder", name)}
		case strings.ContainsAny(value, "\r\n\x00"):
			return &ConfigError{Field: "header", Header: name, Msg: fmt.Sprintf("header %q has a line break in its value", name)}
		}
	}
	if !c.Enabled {
		return nil
	}
	if _, err := ImportURL(c.Endpoint); err != nil {
		return &ConfigError{Field: "endpoint", Msg: err.Error()}
	}
	return nil
}

func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0) {
			return false
		}
	}
	return true
}

// Options configures a Forwarder; zero fields take the defaults.
type Options struct {
	// Client posts the batches; its timeout bounds one attempt.
	Client *http.Client
	// AllowPrivateHosts permits only administrator-approved private HTTP
	// sources.
	AllowPrivateHosts []string
	// ReadPrivateHosts, when present, is authoritative on every import
	// request.
	ReadPrivateHosts func() []string
	// Queue is the capacity of the Observe queue, in ingested batches
	// (each one agent telemetry message's samples).
	Queue int
	// BatchBatches is how many ingested batches one import request
	// aggregates; FlushEvery after its first batch sends it half full.
	BatchBatches int
	// FlushEvery bounds how long a half-full import request waits.
	FlushEvery time.Duration
	// Retries is how many times a retryable failure is tried again;
	// Backoff the first wait, doubled each time unless VM says Retry-After.
	Retries int
	Backoff time.Duration
	// MaxRetryAfter caps VM's Retry-After.
	MaxRetryAfter time.Duration
	// CloseWait bounds how long Close keeps sending what is queued.
	CloseWait time.Duration
	// Now is the clock; tests inject one.
	Now func() time.Time
}

// Defaults for the zero fields of Options.
const (
	DefaultQueue         = 64
	DefaultBatchBatches   = 16
	DefaultFlushEvery     = time.Second
	DefaultRetries       = 3
	DefaultBackoff       = time.Second
	DefaultMaxRetryAfter = 30 * time.Second
	DefaultCloseWait     = 5 * time.Second
	defaultTimeout       = 10 * time.Second
)

func (o Options) withDefaults() Options {
	if o.Client == nil {
		transport := outbound.Transport(func() (proto.NetworkConfig, error) { return proto.NetworkConfig{}, nil }, o.AllowPrivateHosts...)
		if o.ReadPrivateHosts != nil {
			transport = outbound.TransportWithPrivateHosts(func() (proto.NetworkConfig, error) { return proto.NetworkConfig{}, nil }, o.ReadPrivateHosts)
		}
		o.Client = &http.Client{Timeout: defaultTimeout, Transport: transport}
	}
	if o.Queue <= 0 {
		o.Queue = DefaultQueue
	}
	if o.BatchBatches <= 0 {
		o.BatchBatches = DefaultBatchBatches
	}
	if o.FlushEvery <= 0 {
		o.FlushEvery = DefaultFlushEvery
	}
	if o.Retries < 0 {
		o.Retries = 0
	} else if o.Retries == 0 {
		o.Retries = DefaultRetries
	}
	if o.Backoff <= 0 {
		o.Backoff = DefaultBackoff
	}
	if o.MaxRetryAfter <= 0 {
		o.MaxRetryAfter = DefaultMaxRetryAfter
	}
	if o.CloseWait <= 0 {
		o.CloseWait = DefaultCloseWait
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o
}

// active is a configuration ready to use.
type active struct {
	cfg Config
	url string
}

// Forwarder mirrors ingested metrics batches to VictoriaMetrics.
type Forwarder struct {
	opts   Options
	cfg    atomic.Pointer[active] // nil: disabled
	queue  chan []tsdb.Sample
	stop   chan struct{}
	done   chan struct{}
	closed atomic.Bool
	once   sync.Once
	// ctx bounds every post; Close cancels it CloseWait after it began,
	// so a VM that hangs cannot hold the shutdown.
	ctx    context.Context
	cancel context.CancelFunc

	forwarded, dropped, failed atomic.Uint64
	mu                         sync.Mutex
	lastError                  string
	lastErrorAt, lastForwardAt time.Time
}

// New builds a Forwarder, disabled until Configure enables it, and starts
// its sender.
func New(opts Options) *Forwarder {
	opts = opts.withDefaults()
	f := &Forwarder{opts: opts, queue: make(chan []tsdb.Sample, opts.Queue), stop: make(chan struct{}), done: make(chan struct{})}
	f.ctx, f.cancel = context.WithCancel(context.Background())
	go f.run()
	return f
}

// Configure switches the forwarding to cfg at once: the next batch goes to
// the new endpoint, and a disabled configuration stops both taking and
// sending. An invalid enabled configuration is refused and the old one
// kept.
func (f *Forwarder) Configure(cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if !cfg.Enabled {
		f.cfg.Store(nil)
		return nil
	}
	u, _ := ImportURL(cfg.Endpoint)
	headers := make(map[string]string, len(cfg.Headers))
	for k, v := range cfg.Headers {
		headers[k] = v
	}
	cfg.Headers = headers
	f.cfg.Store(&active{cfg: cfg, url: u})
	return nil
}

// Observe queues one ingested batch when forwarding is on. It never blocks:
// a full queue drops the batch and counts its samples.
func (f *Forwarder) Observe(batch []tsdb.Sample) {
	if len(batch) == 0 || f.cfg.Load() == nil {
		return
	}
	if f.closed.Load() {
		f.dropped.Add(uint64(len(batch)))
		return
	}
	select {
	case f.queue <- batch:
	default:
		f.dropped.Add(uint64(len(batch)))
	}
}

// Status is what the forwarding did since the server started.
type Status struct {
	Enabled  bool
	Endpoint string // the import URL in use; empty when off
	// Forwarded counts samples VM accepted; Dropped those lost before
	// sending (the queue was full); Failed those VM refused or that could
	// not be delivered.
	Forwarded, Dropped, Failed uint64
	Queued                     int
	LastError                  string
	LastErrorAt, LastForwardAt time.Time
}

// Status reports the forwarding's state and counters.
func (f *Forwarder) Status() Status {
	st := Status{Forwarded: f.forwarded.Load(), Dropped: f.dropped.Load(), Failed: f.failed.Load(), Queued: len(f.queue)}
	if a := f.cfg.Load(); a != nil {
		st.Enabled, st.Endpoint = true, a.url
	}
	f.mu.Lock()
	st.LastError, st.LastErrorAt, st.LastForwardAt = f.lastError, f.lastErrorAt, f.lastForwardAt
	f.mu.Unlock()
	return st
}

// Samples exposes the forwarder's counters for the gateway's /metrics
// exposition, the way uxIngestSamples does for the request store: a loss
// only a scrape would otherwise not notice.
func (f *Forwarder) Samples() func() []tsdb.Sample {
	return func() []tsdb.Sample {
		st := f.Status()
		tms := f.opts.Now().UnixMilli()
		labels := map[string]string{"node": "server"}
		value := func(metric string, v uint64) tsdb.Sample {
			return tsdb.Sample{Metric: "aiseed_metricforward_" + metric, Labels: labels, Value: float64(v), TimeMS: tms}
		}
		return []tsdb.Sample{
			value("forwarded_total", st.Forwarded),
			value("dropped_total", st.Dropped),
			value("failed_total", st.Failed),
			{Metric: "aiseed_metricforward_queued", Labels: labels, Value: float64(st.Queued), TimeMS: tms},
		}
	}
}

// Close stops taking batches, sends what is queued within CloseWait and
// stops the sender. Batches observed during or after Close are dropped and
// counted. Close is idempotent.
func (f *Forwarder) Close() {
	f.once.Do(func() {
		f.closed.Store(true)
		close(f.stop)
		deadline := time.AfterFunc(f.opts.CloseWait, f.cancel)
		<-f.done
		deadline.Stop()
		f.cancel()
		// Batches that raced in after the sender's last drain.
		for len(f.queue) > 0 {
			<-f.queue
		}
	})
}

// run is the sender: it aggregates the queue's batches into import requests
// and posts each with the configuration of the moment. On stop it sends
// what is queued, as long as Close's deadline allows, and counts the rest
// as dropped.
func (f *Forwarder) run() {
	defer close(f.done)
	var agg [][]tsdb.Sample
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	samples := func() int {
		n := 0
		for _, b := range agg {
			n += len(b)
		}
		return n
	}
	send := func() {
		if len(agg) > 0 && f.ctx.Err() == nil {
			f.post(f.ctx, agg)
		} else if len(agg) > 0 {
			f.dropped.Add(uint64(samples()))
		}
		agg = agg[:0]
		timer.Stop()
	}
	for {
		select {
		case b := <-f.queue:
			if len(agg) == 0 {
				timer.Reset(f.opts.FlushEvery)
			}
			agg = append(agg, b)
			if len(agg) >= f.opts.BatchBatches {
				send()
			}
		case <-timer.C:
			send()
		case <-f.stop:
		drain:
			for {
				select {
				case b := <-f.queue:
					agg = append(agg, b)
					if len(agg) >= f.opts.BatchBatches {
						send()
					}
				default:
					break drain
				}
			}
			send()
			return
		}
	}
}

func (f *Forwarder) noteError(msg string) {
	f.mu.Lock()
	f.lastError, f.lastErrorAt = msg, f.opts.Now()
	f.mu.Unlock()
}

func (f *Forwarder) noteForward() {
	f.mu.Lock()
	f.lastForwardAt = f.opts.Now()
	f.mu.Unlock()
}
