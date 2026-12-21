package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/store"
	"gorm.io/gorm"
)

func TestCancelQueuedAgentRunStopsAdmissionAfterItsInitialRead(t *testing.T) {
	a := newBenchmarkAdmission(t, "cancel_queued_admission_race")
	dep, node := a.managedTarget(t, "race-node")
	run, err := a.store.CreateBenchmarkRun(&store.BenchmarkRun{Name: "waiting", TargetKind: "instance", DeploymentID: dep.ID, InstanceUUID: "race-node-leader", LoadOrigin: node.UUID, State: "queued"}, store.BenchmarkConflictQueue)
	if err != nil {
		t.Fatal(err)
	}
	read, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	var held atomic.Bool
	const callback = "test:queued_cancel_initial_read"
	if err := a.store.DB().Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "BenchmarkRun" && held.CompareAndSwap(false, true) {
			close(read)
			<-release
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.store.DB().Callback().Query().Remove(callback) })
	var executing atomic.Bool
	var calls, syncs atomic.Int32
	deps := a.handlers.d
	deps.CallNode = func(_ context.Context, uuid, method string, params any) (json.RawMessage, error) {
		calls.Add(1)
		if uuid != node.UUID || method != proto.RPCBenchCancel || params != (proto.BenchmarkCancelParams{ID: run.ID}) {
			return nil, fmt.Errorf("unexpected cancellation request")
		}
		executing.Store(false)
		return json.Marshal(proto.BenchmarkCancelResult{ID: run.ID, State: "canceled", Running: false})
	}
	deps.NodeSync = nodeSyncCallbacks{full: func(uuid string) error {
		syncs.Add(1)
		current, err := a.store.GetBenchmarkRun(run.ID)
		if err != nil {
			return err
		}
		if uuid != node.UUID || current.State != "canceled" {
			return fmt.Errorf("desired state did not withdraw canceled run")
		}
		executing.Store(false)
		return nil
	}}
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/benchmarks/%d/cancel", run.ID), nil)
	req.Header.Set("Authorization", "Bearer "+a.token)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); Router(deps).ServeHTTP(rec, req) }()
	select {
	case <-read:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel never read queued run")
	}
	out, err := a.store.AdmitBenchmarkRuns(store.BenchmarkAdmissionRound{Now: time.Now().UTC(), MaxWait: time.Hour, Admit: []store.BenchmarkAdmission{{RunID: run.ID, TargetSnapshot: `{"target_kind":"instance"}`}}})
	if err != nil || len(out.Admitted) != 1 {
		t.Fatalf("admission=%+v err=%v", out, err)
	}
	// The agent receives admitted desired state while the endpoint still holds its queued read.
	executing.Store(true)
	releaseOnce.Do(func() { close(release) })
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not return")
	}
	if rec.Code != http.StatusOK || executing.Load() || calls.Load() != 1 || syncs.Load() != 1 {
		t.Fatalf("status=%d executing=%v calls=%d syncs=%d body=%s", rec.Code, executing.Load(), calls.Load(), syncs.Load(), rec.Body)
	}
}

func TestCancelUnclaimedQueuedAgentRunNeedsNoLiveAgent(t *testing.T) {
	a := newBenchmarkAdmission(t, "cancel_queued_offline")
	run, err := a.store.CreateBenchmarkRun(&store.BenchmarkRun{Name: "offline waiting", LoadOrigin: "offline-node", State: "queued"}, store.BenchmarkConflictQueue)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/benchmarks/%d/cancel", run.ID), nil)
	req.Header.Set("Authorization", "Bearer "+a.token)
	rec := httptest.NewRecorder()
	Router(a.handlers.d).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("queued cancel without agent: %d %s", rec.Code, rec.Body)
	}
	got, err := a.store.GetBenchmarkRun(run.ID)
	if err != nil || got.State != "canceled" {
		t.Fatalf("queued run=%+v err=%v", got, err)
	}
}
