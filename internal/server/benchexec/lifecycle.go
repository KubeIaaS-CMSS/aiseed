package benchexec

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

// CancelTimeout bounds how long a cancellation waits for a server execution
// to stop before it is reported as unconfirmed.
const CancelTimeout = 10 * time.Second

// Wake timing of the admission loop (ADR 0097 decision 4).
const (
	// coalesce merges the changes that wake the loop into one round.
	coalesce = 500 * time.Millisecond
	// expiryTick runs a round without any change, only for the wait limit.
	expiryTick = 30 * time.Second
)

// NodeSync pushes a node its desired state, which lists the runs it executes.
type NodeSync interface {
	SyncNode(uuid string) error
}

// ExecutionStore is the persistence surface used by the execution lifecycle.
// SnapshotReader supplies the target facts, and writes are bound to a context.
type ExecutionStore interface {
	SnapshotReader
	BenchmarkExecutionWrites(context.Context) store.BenchmarkExecutionWrites
	CountQueuedBenchmarkRuns() (int64, error)
	ActiveBenchmarkRuns() ([]store.ActiveBenchmarkRun, error)
	BenchmarkQueuePolicy() store.BenchmarkQueuePolicy
	GetBenchmarkRun(uint) (*store.BenchmarkRun, error)
	NodeByUUID(string) (*store.Node, error)
	GetDeploymentForTenant(uint, uint) (*store.Deployment, error)
	InstancesForDeploymentForTenant(uint, uint) ([]store.Instance, error)
	InstanceByUUIDForTenant(string, uint) (*store.Instance, error)
}

// Deps is what the executor needs from the server.
type Deps struct {
	Store ExecutionStore
	Bus   *bus.Bus
	// NodeSync tells a load origin node its admitted runs; nil skips it.
	NodeSync NodeSync
	// Secretbox decrypts a run's stored endpoint key.
	Secretbox *auth.Secretbox
	// ArtifactDir is where server executions write per-request detail.
	ArtifactDir string
	// MetricsIngest, when set, receives process samples for the TSDB.
	MetricsIngest func(node string, samples []proto.MetricSample)
	// Transport is the guarded outbound transport external load goes through.
	Transport func() http.RoundTripper
	// LoopbackURL is the address this server reaches its own gateway on.
	LoopbackURL func() string
	// GatewayCredential reuses local gateway authentication at admission.
	GatewayCredential func(bearer string) error
	Log               *slog.Logger
}

// Executor admits queued runs and executes server-origin runs, one server
// lifetime at a time. It holds no state of its own beyond a pointer to the lifetime
// in progress, so a cancellation can find the executor's executions.
type Executor struct {
	d Deps

	mu      sync.Mutex
	current *lifetime
}

// New builds the executor; Run starts its work.
func New(d Deps) *Executor {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.Transport == nil {
		d.Transport = func() http.RoundTripper { return http.DefaultTransport }
	}
	return &Executor{d: d}
}

// errCanceledByUser is the cause of an execution a cancellation stopped; an
// execution whose executor stopped has the executor's cause instead.
var errCanceledByUser = errors.New("benchmark canceled")

// lifetime is the executor's state for one server lifetime: the executions it
// started. It is created when the executor begins and dropped when it returns.
type lifetime struct {
	ctx    context.Context
	writes store.BenchmarkExecutionWrites
	wg     sync.WaitGroup

	mu         sync.Mutex
	executions map[uint]*execution
}

type execution struct {
	cancel context.CancelCauseFunc
	done   chan struct{}
}

// Run does the executor's work for one server lifetime (ADR 0097 decision
// 5): fail what a previous server left running, start the admitted server runs,
// admit, then keep admitting and executing as runs change, until ctx ends.
// It returns once every execution it started has returned.
func (e *Executor) Run(ctx context.Context) {
	t := &lifetime{ctx: ctx, writes: e.d.Store.BenchmarkExecutionWrites(ctx), executions: map[uint]*execution{}}
	// Subscribe first, so no change between the sweeps below and the loop
	// is missed.
	var events <-chan bus.Event
	if e.d.Bus != nil {
		sub := e.d.Bus.Subscribe(256, "benchmark", "instance")
		defer sub.Close()
		events = sub.C()
	}
	e.mu.Lock()
	if e.current != nil {
		e.mu.Unlock()
		e.d.Log.Error("benchmark executor already running")
		return
	}
	e.current = t
	e.mu.Unlock()
	defer func() {
		t.wg.Wait()
		e.setLifetime(nil)
	}()

	for {
		if _, err := t.writes.FailInterrupted(nil, true); err == nil {
			break
		} else {
			e.d.Log.Warn("recover interrupted server benchmarks", "err", err)
		}
		timer := time.NewTimer(coalesce)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	e.startPending(t)
	if e.admit(t) {
		e.startPending(t)
	}

	expiry := time.NewTicker(expiryTick)
	defer expiry.Stop()
	wake := time.NewTimer(coalesce)
	wake.Stop()
	armed, starts := false, false
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-events:
			if ev.Topic == "benchmark" {
				e.stopIfCanceled(t, ev.Key)
				// A run created straight into pending, or admitted by
				// another loop, waits for a claim.
				starts = starts || ev.Reason == "created" || ev.Reason == "admitted"
			}
			if !armed {
				wake.Reset(coalesce)
				armed = true
			}
		case <-wake.C:
			armed = false
			if e.admit(t) || starts {
				e.startPending(t)
			}
			starts = false
		case <-expiry.C:
			// Also the backstop for a creation whose event was merged
			// into a later one.
			e.admit(t)
			e.startPending(t)

		}
	}
}

func (e *Executor) setLifetime(t *lifetime) {
	e.mu.Lock()
	e.current = t
	e.mu.Unlock()
}

func (e *Executor) currentLifetime() *lifetime {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.current
}

// startPending claims and starts every admitted server-origin run this executor
// is not executing yet.
func (e *Executor) startPending(t *lifetime) {
	runs, err := t.writes.PendingServerRuns()
	if err != nil {
		if t.ctx.Err() == nil {
			e.d.Log.Warn("list admitted server benchmark runs", "err", err)
		}
		return
	}
	for i := range runs {
		if t.ctx.Err() != nil {
			return
		}
		run := &runs[i]
		claimed, err := t.writes.Claim(run.ID)
		if err != nil || !claimed {
			continue
		}
		t.start(e, run)
	}
}

func (t *lifetime) start(e *Executor, run *store.BenchmarkRun) {
	ctx, cancel := context.WithCancelCause(t.ctx)
	ex := &execution{cancel: cancel, done: make(chan struct{})}
	t.mu.Lock()
	t.executions[run.ID] = ex
	t.mu.Unlock()
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		defer func() {
			cancel(nil)
			t.mu.Lock()
			delete(t.executions, run.ID)
			t.mu.Unlock()
			close(ex.done)
		}()
		e.Execute(ctx, t.writes, run)
	}()
}

func (t *lifetime) lookup(id uint) *execution {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.executions[id]
}

func (t *lifetime) executing() []uint {
	t.mu.Lock()
	defer t.mu.Unlock()
	ids := make([]uint, 0, len(t.executions))
	for id := range t.executions {
		ids = append(ids, id)
	}
	return ids
}

// stopIfCanceled stops a local execution when a committed cancellation event arrives.
func (e *Executor) stopIfCanceled(t *lifetime, key string) {
	id, err := strconv.ParseUint(key, 10, 64)
	if err != nil {
		return
	}
	ex := t.lookup(uint(id))
	if ex == nil {
		return
	}
	run, err := e.d.Store.GetBenchmarkRun(uint(id))
	if err == nil && run.State == "canceled" {
		ex.cancel(errCanceledByUser)
	}
}

// Cancel stops a local execution of run id and
// waits for it to return, at most CancelTimeout. The run is already written
// canceled. Without an active executor there is nothing to stop.
func (e *Executor) Cancel(id uint) error {
	t := e.currentLifetime()
	if t == nil {
		return nil
	}
	ex := t.lookup(id)
	if ex == nil {
		return nil
	}
	ex.cancel(errCanceledByUser)
	timer := time.NewTimer(CancelTimeout)
	defer timer.Stop()
	select {
	case <-ex.done:
		return nil
	case <-timer.C:
		return fmt.Errorf("server execution did not stop within %s", CancelTimeout)
	}
}
