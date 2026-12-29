package proxy

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/proxy/plane"
)

type tenantQuotaAdmissionFake struct {
	limit int64
	used  int64
}

func (f *tenantQuotaAdmissionFake) ReserveRequestSlot(uint, uint) (bool, error) {
	if f.used >= f.limit {
		return false, plane.ErrRequestQuotaExceeded
	}
	f.used++
	return true, nil
}
func (f *tenantQuotaAdmissionFake) RenewRequestSlot(uint, uint) error { return nil }
func (f *tenantQuotaAdmissionFake) ReleaseRequestSlot(uint, uint) error {
	f.used--
	return nil
}

func TestAdmissionGateTenantQuotaIsHardAndReleases(t *testing.T) {
	g := newAdmissionGate()
	fake := &tenantQuotaAdmissionFake{limit: 1}
	release, err := g.acquireTenantRequestQuota(fake, 7, func() {})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.acquireTenantRequestQuota(fake, 7, func() {}); err == nil {
		t.Fatal("second tenant request crossed the hard quota")
	} else {
		if !errors.Is(err, plane.ErrRequestQuotaExceeded) {
			t.Fatalf("quota error=%v", err)
		}
	}
	release()
	release, err = g.acquireTenantRequestQuota(fake, 7, func() {})
	if err != nil {
		t.Fatalf("quota was not released: %v", err)
	}
	release()
}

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
	var acquired atomic.Int64
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel, ok := g.acquire(1, max, 0, now)
			if ok {
				acquired.Add(1)
				rel()
			}
		}()
	}
	wg.Wait()
	// All should succeed because each releases immediately.
	if got := acquired.Load(); got != 100 {
		t.Fatalf("%d of 100 immediate acquires failed", 100-got)
	}
	if got := g.conns[1].Load(); got != 0 {
		t.Fatalf("counter = %d after all releases, want 0", got)
	}
}

// The window clears only the seconds that have passed: a count from 60
// seconds ago stops limiting, but one from 30 seconds ago still counts.
func TestAdmissionGateWindowPartialAdvance(t *testing.T) {
	g := newAdmissionGate()
	base := time.Unix(1000, 0)
	if _, ok := g.acquire(1, 0, 2, base); !ok {
		t.Fatal("first request should succeed")
	}
	half := base.Add(30 * time.Second)
	if _, ok := g.acquire(1, 0, 2, half); !ok {
		t.Fatal("second request should succeed")
	}
	if _, ok := g.acquire(1, 0, 2, half.Add(time.Second)); ok {
		t.Fatal("third request inside the window should fail")
	}
	// 60 seconds after the first request its slot has aged out, but the
	// request 30 seconds ago still counts: one slot is free, not two.
	later := base.Add(60 * time.Second)
	if _, ok := g.acquire(1, 0, 2, later); !ok {
		t.Fatal("the 60-second-old request should no longer count")
	}
	if _, ok := g.acquire(1, 0, 2, later.Add(time.Second)); ok {
		t.Fatal("the 30-second-old request should still count")
	}
}

// Keys that stop arriving are forgotten once their window has aged out; a
// key with a request in flight is kept, and its limits still apply when it
// returns after being forgotten.
func TestAdmissionGateForgetsIdleKeys(t *testing.T) {
	g := newAdmissionGate()
	base := time.Unix(1000, 0)
	release, ok := g.acquire(1, 1, 1, base)
	if !ok {
		t.Fatal("first request should succeed")
	}
	// An RPM-only key leaves just a window behind.
	if _, ok := g.acquire(2, 0, 5, base); !ok {
		t.Fatal("RPM-only request should succeed")
	}
	// 61 seconds later the next acquire sweeps: the idle RPM-only key is
	// forgotten, the key with a request in flight is not.
	if _, ok := g.acquire(3, 0, 0, base.Add(61*time.Second)); !ok {
		t.Fatal("unlimited request should succeed")
	}
	if _, ok := g.windows[2]; ok {
		t.Fatal("idle RPM-only key's window was not forgotten")
	}
	if _, ok := g.conns[1]; !ok {
		t.Fatal("key with a request in flight was forgotten")
	}
	// Once it is released and aged out, the next sweep forgets it too.
	release()
	later := base.Add(122 * time.Second)
	if _, ok := g.acquire(3, 0, 0, later); !ok {
		t.Fatal("unlimited request should succeed")
	}
	if _, ok := g.conns[1]; ok {
		t.Fatal("released and aged-out key was not forgotten")
	}
	// A forgotten key starts from a clean slate, with its limits intact.
	if _, ok := g.acquire(1, 1, 0, later); !ok {
		t.Fatal("returning key should acquire again")
	}
	if _, ok := g.acquire(1, 1, 0, later); ok {
		t.Fatal("returning key's concurrency limit was lost with its state")
	}
}
