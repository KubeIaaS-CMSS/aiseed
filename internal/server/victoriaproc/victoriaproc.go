// Package victoriaproc runs VictoriaMetrics or VictoriaLogs as a child
// process of the control plane (ADR 0087).
//
// It owns the lifecycle only: start the binary on a loopback port, wait until
// /health answers, restart the process with exponential backoff when it dies,
// and re-launch it with a new -retentionPeriod when the data retention
// setting changes. The write and read paths stay in tsdbvm and logsvl — they
// only ever see an endpoint.
//
// The package is a leaf: it depends on the standard library alone, so the
// assembly root can own it without dragging anything else in.
package victoriaproc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"
)

const (
	// Metrics and Logs name the two processes. They appear in log fields and
	// in error messages, so an operator can tell which one failed.
	Metrics = "victoria-metrics"
	Logs    = "victoria-logs"

	// DefaultPortTries is how many consecutive ports one start walks before
	// giving up. Ten ports around the default keeps a port that is taken from
	// being fatal without scanning the ephemeral range.
	DefaultPortTries = 10
	// DefaultStartTimeout bounds the wait for /health after a spawn: a local
	// static binary either answers within a second or is not going to.
	DefaultStartTimeout = 10 * time.Second
	// DefaultStopTimeout bounds SIGTERM before SIGKILL. Both binaries flush
	// their storage on SIGTERM, which is fast for a local instance.
	DefaultStopTimeout = 10 * time.Second

	// minRetention is VM/VL's own floor: neither accepts less than a day, and
	// the data retention setting's range starts at one day as well.
	minRetention = 24 * time.Hour
)

// Tunables, vars rather than consts so tests do not wait seconds for a
// backoff they are only trying to observe.
var (
	healthInterval    = 50 * time.Millisecond
	restartBackoffMin = time.Second
	restartBackoffMax = 30 * time.Second
)

// Options is what one process needs. Everything except Logger is required;
// the zero value is not a valid configuration on purpose — a missing binary,
// data directory or retention is a wiring mistake, not a default.
type Options struct {
	// Kind is Metrics or Logs.
	Kind string
	// Binary is the executable to run, already resolved for GOOS/GOARCH.
	Binary string
	// DataDir is -storageDataPath: where the process keeps its data.
	DataDir string
	// Retention is -retentionPeriod, at least 24h.
	Retention time.Duration
	// Port is the first loopback port to try; the rest follow it.
	Port int
	// PortTries bounds the walk; zero means DefaultPortTries.
	PortTries int
	// StartTimeout bounds the wait for /health; zero means DefaultStartTimeout.
	StartTimeout time.Duration
	// StopTimeout bounds SIGTERM before SIGKILL; zero means DefaultStopTimeout.
	StopTimeout time.Duration
	// Logger receives the child's output, one record per line, with the
	// process kind as the source field. Nil discards it.
	Logger *slog.Logger
	// Env replaces the child's environment when set. Tests use it; production
	// leaves it nil and inherits the server's.
	Env []string
	// MinFreeDiskSpaceBytes is -storage.minFreeDiskSpaceBytes. Zero means
	// the caller did not set it and the binary default applies.
	MinFreeDiskSpaceBytes int64
	// ExtraArgs are appended after the shared flags, so a Kind-specific set
	// of tunables can be passed without the caller knowing the flag syntax.
	ExtraArgs []string
}

// generation is one running child process. Every spawn creates one, so a
// waiter goroutine can report on exactly the process it was started for,
// even after a restart replaced it.
type generation struct {
	cmd    *exec.Cmd
	port   int
	exited chan struct{}
	stderr *tailBuffer
	// writers flush the lines that arrived without a trailing newline once the
	// child is gone.
	writers []*lineWriter
	// exits and life are the lifecycle this generation belongs to: Restart
	// replaces both, so a late exit from the old life is not mistaken for a
	// crash of the new one.
	exits chan error
	life  context.Context
}

// Proc is a supervised VictoriaMetrics or VictoriaLogs process.
type Proc struct {
	opts   Options
	log    *slog.Logger
	client *http.Client

	mu          sync.Mutex
	current     *generation
	port        int
	exits       chan error
	lifeCtx     context.Context
	cancel      context.CancelFunc
	supervising bool
	stopped     bool
	done        chan struct{}
}

// Start launches the process and returns once /health answers, or once the
// configured ports are exhausted. The returned Proc supervises the process
// until Stop or Restart.
func Start(ctx context.Context, opts Options) (*Proc, error) {
	opts, err := normalize(opts)
	if err != nil {
		return nil, err
	}
	p := &Proc{
		opts:   opts,
		log:    opts.Logger,
		client: loopbackClient(),
	}
	if err := p.begin(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

// begin starts one supervised life: a fresh context, exit channel and
// supervisor, then the first successful spawn.
func (p *Proc) begin(ctx context.Context) error {
	lifeCtx, cancel := context.WithCancel(context.Background())
	p.mu.Lock()
	exits := make(chan error, 8)
	p.exits = exits
	p.lifeCtx = lifeCtx
	p.cancel = cancel
	p.done = make(chan struct{})
	p.supervising = true
	p.stopped = false
	p.current = nil
	p.mu.Unlock()

	if err := p.startAttempt(lifeCtx); err != nil {
		cancel()
		p.mu.Lock()
		p.supervising = false
		p.mu.Unlock()
		close(p.done)
		return err
	}
	go p.supervise(lifeCtx, exits)
	return nil
}

// startAttempt walks the ports until one produces a healthy process. Only a
// port that is already taken moves the walk on; every other failure is
// reported as is, because ten futile spawns would hide the real cause.
func (p *Proc) startAttempt(ctx context.Context) error {
	var last error
	for i := 0; i < p.opts.PortTries; i++ {
		port := p.opts.Port + i
		if port > 65535 {
			break
		}
		err := p.attempt(ctx, port)
		if err == nil {
			return nil
		}
		if !errors.Is(err, errAddrInUse) {
			return err
		}
		last = err
		p.log.Warn("victoria port is taken; trying the next one", "kind", p.opts.Kind, "port", port)
	}
	if last == nil {
		last = errors.New("no port left to try")
	}
	return fmt.Errorf("%s: could not start on ports %d..%d: %w",
		p.opts.Kind, p.opts.Port, p.opts.Port+p.opts.PortTries-1, last)
}

// attempt spawns one generation and waits for it to answer /health. A
// generation that never becomes healthy is terminated here so the next port
// starts from a clean state.
func (p *Proc) attempt(ctx context.Context, port int) error {
	g, err := p.spawn(ctx, port)
	if err != nil {
		return err
	}
	if err := p.awaitHealth(ctx, g); err != nil {
		p.terminate(g)
		return err
	}
	return nil
}

// RestartWith re-launches the process with a new retention, disk space floor
// and extra args. The port is kept when it is still available, so an endpoint
// already handed to tsdbvm or logsvl stays valid across the restart.
func (p *Proc) RestartWith(ctx context.Context, retention time.Duration, minFreeBytes int64, extraArgs []string) error {
	if retention < minRetention {
		return fmt.Errorf("%s: retention %s is below the %s floor", p.opts.Kind, retention, minRetention)
	}
	port := p.Port()
	if err := p.halt(ctx); err != nil {
		return err
	}
	p.mu.Lock()
	p.opts.Retention = retention
	p.opts.MinFreeDiskSpaceBytes = minFreeBytes
	p.opts.ExtraArgs = extraArgs
	if port != 0 {
		p.opts.Port = port
	}
	p.mu.Unlock()
	return p.begin(ctx)
}

// Stop terminates the process and its supervisor. It is safe to call twice.
func (p *Proc) Stop(ctx context.Context) error {
	return p.halt(ctx)
}

// Endpoint is the base URL the write and read paths use. It is empty before
// the first successful start.
func (p *Proc) Endpoint() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.port == 0 || p.stopped {
		return ""
	}
	return "http://" + loopbackAddr(p.port)
}

// Port is the port the process listens on; zero before the first start.
func (p *Proc) Port() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.port
}

// Retention is the retention the running process was started with.
func (p *Proc) Retention() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.opts.Retention
}

// ExtraArgs returns the kind-specific flags the process was started with,
// so a restart can carry them without the caller knowing the flag set.
func (p *Proc) ExtraArgs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.opts.ExtraArgs...)
}

// halt cancels the supervisor and terminates the child: SIGTERM first so the
// binary flushes its storage, SIGKILL only when it does not.
func (p *Proc) halt(ctx context.Context) error {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return nil
	}
	p.stopped = true
	g := p.current
	cancel := p.cancel
	supervising := p.supervising
	done := p.done
	p.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	if g != nil && g.cmd.Process != nil {
		if err := g.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			// Already gone: the waiter closes exited just the same.
			p.log.Debug("victoria process signalled after it exited", "kind", p.opts.Kind, "err", err)
		}
		select {
		case <-g.exited:
		case <-time.After(p.opts.StopTimeout):
			p.log.Warn("victoria process ignored SIGTERM; killing it", "kind", p.opts.Kind, "timeout", p.opts.StopTimeout)
			_ = g.cmd.Process.Kill()
			select {
			case <-g.exited:
			case <-ctx.Done():
				return ctx.Err()
			}
		case <-ctx.Done():
			_ = g.cmd.Process.Kill()
			<-g.exited
			return ctx.Err()
		}
	}
	if supervising {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	p.mu.Lock()
	p.current = nil
	p.mu.Unlock()
	return nil
}

// args is the command line both binaries share.
func (p *Proc) args(port int, retention time.Duration) []string {
	a := []string{
		"-storageDataPath=" + p.opts.DataDir,
		"-retentionPeriod=" + retentionArg(retention),
		"-httpListenAddr=" + loopbackAddr(port),
	}
	if p.opts.MinFreeDiskSpaceBytes > 0 {
		a = append(a, "-storage.minFreeDiskSpaceBytes="+strconv.FormatInt(p.opts.MinFreeDiskSpaceBytes, 10))
	}
	a = append(a, p.opts.ExtraArgs...)
	return a
}

// retentionArg renders a duration the way both binaries accept it: whole days
// when it is whole days, hours otherwise. The retention is validated to be at
// least a day, so the day form is the normal one.
func retentionArg(d time.Duration) string {
	if d%(24*time.Hour) == 0 {
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	}
	if d%time.Hour == 0 {
		return strconv.Itoa(int(d/time.Hour)) + "h"
	}
	return strconv.Itoa(int(d/time.Minute)) + "m"
}

func loopbackAddr(port int) string {
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
}

// loopbackClient talks to the child only. It ignores the proxy environment:
// a health check of a local process must never be routed through a proxy.
func loopbackClient() *http.Client {
	return &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			Proxy:             nil,
			DialContext:       (&net.Dialer{Timeout: time.Second}).DialContext,
			DisableKeepAlives: true,
		},
	}
}

// normalize fills defaults and rejects a configuration that cannot work.
func normalize(opts Options) (Options, error) {
	switch opts.Kind {
	case "":
		opts.Kind = Metrics
	case Metrics, Logs:
	default:
		return Options{}, fmt.Errorf("victoriaproc: unknown kind %q (want %q or %q)", opts.Kind, Metrics, Logs)
	}
	if opts.Binary == "" {
		return Options{}, errors.New("victoriaproc: no binary path")
	}
	if opts.DataDir == "" {
		return Options{}, errors.New("victoriaproc: no data directory")
	}
	if opts.Retention < minRetention {
		return Options{}, fmt.Errorf("victoriaproc: retention %s is below the %s floor both binaries enforce", opts.Retention, minRetention)
	}
	if opts.Port <= 0 || opts.Port > 65535 {
		return Options{}, fmt.Errorf("victoriaproc: port %d is out of range", opts.Port)
	}
	if opts.PortTries <= 0 {
		opts.PortTries = DefaultPortTries
	}
	if opts.Port+opts.PortTries-1 > 65535 {
		opts.PortTries = 65535 - opts.Port + 1
	}
	if opts.StartTimeout <= 0 {
		opts.StartTimeout = DefaultStartTimeout
	}
	if opts.StopTimeout <= 0 {
		opts.StopTimeout = DefaultStopTimeout
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return opts, nil
}
