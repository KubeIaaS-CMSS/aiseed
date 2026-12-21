package api

import (
	"context"
	"net/http"
	"testing"

	"aiseed.ai/aiseed/internal/server/benchexec"
	"aiseed.ai/aiseed/internal/server/store"
)

// serverBenchmarks is the server-side executor as the app builds it, over
// these handlers' dependencies.
func (a *apiHandlers) serverBenchmarks() *benchexec.Executor {
	return benchexec.New(benchexec.Deps{
		Store: a.d.Store, Bus: a.d.Bus, NodeSync: a.d.NodeSync, Secretbox: a.d.AISecretbox,
		ArtifactDir: a.d.Benchmarks.ArtifactDir, MetricsIngest: a.d.MetricsIngest,
		Transport:   func() http.RoundTripper { return a.outboundTransport() },
		LoopbackURL: a.serverSettings().LoopbackURL,
	})
}

// runServerBenchmark executes run to its end the way a leader term does,
// after claiming it when it is still pending.
func (a *apiHandlers) runServerBenchmark(ctx context.Context, run *store.BenchmarkRun) {
	writes := a.d.Store.BenchmarkExecutionWrites(ctx)
	if run.State == "pending" {
		_, _ = writes.Claim(run.ID)
	}
	a.serverBenchmarks().Execute(ctx, writes, run)
}

// withBenchmarkExecutor runs a leader term of the executor over d for the rest
// of the test, as the app does on the leader, and hands the handlers its
// cancel. d.Bus must be the bus the store publishes on, or the term only
// sees new runs on its periodic round.
func withBenchmarkExecutor(t *testing.T, d Deps) Deps {
	t.Helper()
	exec := (&apiHandlers{d: d}).serverBenchmarks()
	d.Benchmarks.Executions = exec
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { exec.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return d
}
