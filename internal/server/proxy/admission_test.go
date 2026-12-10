package proxy

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAdmissionGateNoLimits(t *testing.T) {
	g := newAdmissionGate()
	_, ok := g.acquire(1, 0, 0, time.Now())
	if !ok {
		t.Fatal("zero limits should always allow")
	}
}

func TestAdmissionGateConcurrency(t *testing.T) {
	g := newAdmissionGate()
	now := time.Now()

	// Fill up to the limit.
	releases := make([]func(), 0, 3)
	for i := 0; i < 3; i++ {
		rel, ok := g.acquire(1, 3, 0, now)
		if !ok {
			t.Fatalf("acquire %d should succeed", i)
		}
		releases = append(releases, rel)
	}

	// The 4th should be rejected.
	if _, ok := g.acquire(1, 3, 0, now); ok {
		t.Fatal("4th acquire should fail at concurrency limit 3")
	}

	// Release one and the next should succeed.
	releases[0]()
	if _, ok := g.acquire(1, 3, 0, now); !ok {
		t.Fatal("acquire after release should succeed")
	}
}

func TestAdmissionGateRPM(t *testing.T) {
	g := newAdmissionGate()
	now := time.Now()

	for i := 0; i < 5; i++ {
		_, ok := g.acquire(1, 0, 5, now)
		if !ok {
			t.Fatalf("acquire %d should succeed within RPM limit", i)
		}
	}

	if _, ok := g.acquire(1, 0, 5, now); ok {
		t.Fatal("6th acquire should fail at RPM limit 5")
	}

	// After a minute passes, a new slot opens.
	future := now.Add(time.Minute)
	if _, ok := g.acquire(1, 0, 5, future); !ok {
		t.Fatal("acquire after a minute should succeed")
	}
}

func TestAdmissionGateConcurrencyAndRPM(t *testing.T) {
	g := newAdmissionGate()
	now := time.Now()

	// Use up RPM but not concurrency.
	for i := 0; i < 3; i++ {
		rel, ok := g.acquire(1, 10, 3, now)
		if !ok {
			t.Fatalf("acquire %d should succeed", i)
		}
		rel()
	}

	// RPM exhausted, concurrency is free.
	if _, ok := g.acquire(1, 10, 3, now); ok {
		t.Fatal("acquire should fail: RPM exhausted even though concurrency is free")
	}
}

// The in-flight count never passes the limit, however many callers arrive at
// once: acquiring is a compare-and-swap, not a read followed by an add.
func TestAdmissionGateConcurrencyNeverOvershoots(t *testing.T) {
	g := newAdmissionGate()
	now := time.Now()
	const limit = 4
	var inFlight, peak atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 400; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			release, ok := g.acquire(1, limit, 0, now)
			if !ok {
				return
			}
			n := inFlight.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			inFlight.Add(-1)
			release()
		}()
	}
	close(start)
	wg.Wait()
	if got := peak.Load(); got > limit {
		t.Fatalf("peak in flight = %d, want at most %d", got, limit)
	}
}

func TestAdmissionGateConcurrentAcquire(t *testing.T) {
	g := newAdmissionGate()
	now := time.Now()
	const max = 10
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel, ok := g.acquire(1, max, 0, now)
			if ok {
				rel()
			}
		}()
	}
	wg.Wait()
	// All should succeed because each releases immediately.
}
