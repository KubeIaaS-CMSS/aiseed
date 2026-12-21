package app

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/store"
)

func TestRunRecoversOnlyServerOriginBenchmarkRuns(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{MetricsVictoriaMetricsURL: startTestVM(t), LogsVictoriaLogsURL: startTestVL(t),
		Addr:          "127.0.0.1:0",
		DataDir:       dir,
		DBPath:        filepath.Join(dir, "aiseed.db"),
		AdminUser:     "admin",
		AdminPassword: "benchmark-recovery-password",
	}
	first, err := New(cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	// New starts the proxy's route-table goroutine outside of Run; this test
	// never calls Run, so close it explicitly (ordered before the store close
	// three lines down) rather than leak it ticking against a closed db for
	// the rest of the test binary.
	defer first.proxy.Close()
	serverRun, err := first.Store().CreateBenchmarkRun(&store.BenchmarkRun{LoadOrigin: "server", State: "running"}, store.BenchmarkConflictStart)
	if err != nil {
		t.Fatal(err)
	}
	agentRun, err := first.Store().CreateBenchmarkRun(&store.BenchmarkRun{LoadOrigin: "node-1", State: "running"}, store.BenchmarkConflictStart)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Store().UpsertBenchmarkPoint(&store.BenchmarkPoint{RunID: serverRun.ID, Seq: 1, OutputTput: 42}); err != nil {
		t.Fatal(err)
	}
	if err := first.Store().Close(); err != nil {
		t.Fatal(err)
	}

	second, err := New(cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- second.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		recovered, err := second.Store().GetBenchmarkRun(serverRun.ID)
		if err != nil {
			t.Fatal(err)
		}
		if recovered.State == "failed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Run did not recover interrupted benchmark")
		}
		time.Sleep(10 * time.Millisecond)
	}
	serverRun, _ = second.Store().GetBenchmarkRun(serverRun.ID)
	agentRun, _ = second.Store().GetBenchmarkRun(agentRun.ID)
	points, _ := second.Store().ListBenchmarkPoints(serverRun.ID)
	if serverRun.State != "failed" || serverRun.Error != store.BenchmarkErrorServerRestarted || serverRun.Verdict == "" || len(points) != 1 {
		t.Fatalf("server run=%+v points=%+v", serverRun, points)
	}
	if agentRun.State != "running" {
		t.Fatalf("agent-origin run should remain reconcilable: %+v", agentRun)
	}
}
