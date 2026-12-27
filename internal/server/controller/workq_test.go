package controller

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestWorkqCoalescesKeysAndHonorsEarliestDueTime(t *testing.T) {
	q := newWorkq(0)
	start := time.Now()
	q.addAfter("deployment/1", 25*time.Millisecond)
	q.addAfter("deployment/1", 100*time.Millisecond)
	q.addAfter("deployment/2", 5*time.Millisecond)
	q.mu.Lock()
	if len(q.pending) != 2 {
		t.Fatalf("pending keys = %d, want 2", len(q.pending))
	}
	q.mu.Unlock()
	key, ok := q.next()
	if !ok || key != "deployment/2" {
		t.Fatalf("first key = %q, ok=%v, want deployment/2", key, ok)
	}
	if elapsed := time.Since(start); elapsed < 3*time.Millisecond || elapsed > 200*time.Millisecond {
		t.Fatalf("first key elapsed = %v", elapsed)
	}
	key, ok = q.next()
	if !ok || key != "deployment/1" {
		t.Fatalf("second key = %q, ok=%v, want deployment/1", key, ok)
	}
	q.close()
}

func TestWorkqAddUsesDebounceAndAddAfterDelays(t *testing.T) {
	q := newWorkq(15 * time.Millisecond)
	start := time.Now()
	q.add("deployment/1")
	key, ok := q.next()
	if !ok || key != "deployment/1" {
		t.Fatalf("debounced key = %q, ok=%v", key, ok)
	}
	if elapsed := time.Since(start); elapsed < 10*time.Millisecond {
		t.Fatalf("debounce elapsed = %v, want at least 10ms", elapsed)
	}
	start = time.Now()
	q.addAfter("deployment/2", 20*time.Millisecond)
	key, ok = q.next()
	if !ok || key != "deployment/2" {
		t.Fatalf("delayed key = %q, ok=%v", key, ok)
	}
	if elapsed := time.Since(start); elapsed < 15*time.Millisecond {
		t.Fatalf("addAfter elapsed = %v, want at least 15ms", elapsed)
	}
	q.close()
}

func TestWorkqClosePreventsDispatch(t *testing.T) {
	q := newWorkq(0)
	q.add("deployment/closed")
	q.close()
	if key, ok := q.next(); ok || key != "" {
		t.Fatalf("closed queue next = %q, %v; want empty,false", key, ok)
	}
	q.add("deployment/ignored")
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.pending) != 1 {
		t.Fatalf("closed queue pending work changed: %+v", q.pending)
	}
	if _, ok := q.pending["deployment/ignored"]; ok {
		t.Fatal("closed queue accepted new pending work")
	}
}

// A failed reconcile must be retried even when no node ever reports again.
// The batch settlement is a fallback, not the only way back onto the queue.
func TestWorkerRetriesAFailedReconcileWithoutAnEvent(t *testing.T) {
	st, err := store.Open("file:worker_retry?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	// A deployment on a node the store does not know fails the real reconcile
	// before it touches anything else.
	if err := st.DB().Create(&store.Deployment{TenantID: 1, ID: 7, NodeID: 999}).Error; err != nil {
		t.Fatal(err)
	}
	q := newWorkq(0)
	c := &Controller{
		store:        st,
		q:            q,
		retryBackoff: time.Hour,
		log:          slog.New(slog.DiscardHandler),
	}
	q.add(depKey(7))
	done := make(chan struct{})
	go func() { c.worker(context.Background()); close(done) }()
	t.Cleanup(func() { q.close(); <-done })

	deadline := time.After(2 * time.Second)
	for {
		q.mu.Lock()
		at, pending := q.pending[depKey(7)]
		q.mu.Unlock()
		if pending && time.Until(at) > 30*time.Minute {
			return
		}
		select {
		case <-deadline:
			t.Fatal("failed reconcile was not re-queued")
		case <-time.After(5 * time.Millisecond):
		}
	}
}
