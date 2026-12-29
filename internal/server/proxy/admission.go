package proxy

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"aiseed.ai/aiseed/internal/server/proxy/plane"
)

// admissionGate enforces per-token admission limits: a maximum number of
// concurrent in-flight requests and a maximum number of new requests per
// minute. Limits of zero mean no limit. The gate is in-memory and
// per-process; it does not persist and is not shared across instances.
//
// The maps, each counter's reservation and every window update all happen
// under mu: a counter deleted at zero load can never be reserved
// afterwards, so no request ever holds a slot on state the gate forgot.
// Only release runs outside mu, on the atomic counter it reserved under
// mu; an entry is forgotten only at zero in-flight, when no release is
// pending. Windows need no lock of their own once every access is under
// mu. The critical section is a map lookup, a compare-and-swap and a 60
// slot sum, so the per-request cost stays flat.
type admissionGate struct {
	mu        sync.Mutex
	conns     map[uint]*atomic.Int64
	windows   map[uint]*slidingWindow
	lastSweep int64 // unix seconds of the last idle eviction
	quotaSeq  atomic.Uint64
}

// slidingWindow tracks request counts per second over a 60-second window.
type slidingWindow struct {
	slots   [60]int
	lastSec int64
}

func newAdmissionGate() *admissionGate {
	g := &admissionGate{conns: map[uint]*atomic.Int64{}, windows: map[uint]*slidingWindow{}}
	g.quotaSeq.Store(uint64(time.Now().UnixNano()))
	return g
}

const tenantRequestQuotaRenewInterval = 10 * time.Minute

// acquireTenantRequestQuota reserves one tenant concurrent-request slot. The
// reservation stays pending and is renewed while the request is alive, so a
// long SSE response remains counted and a crashed process is reclaimed by the
// normal quota recovery sweep.
func (g *admissionGate) acquireTenantRequestQuota(source plane.RequestQuota, tenantID uint, cancel context.CancelFunc) (func(), error) {
	if source == nil || tenantID == 0 {
		return func() {}, nil
	}
	resourceID := uint(g.quotaSeq.Add(1))
	if resourceID == 0 {
		resourceID = uint(g.quotaSeq.Add(1))
	}
	reserved, err := source.ReserveRequestSlot(tenantID, resourceID)
	if err != nil {
		return nil, err
	}
	if !reserved {
		return func() {}, nil
	}
	done := make(chan struct{})
	var once sync.Once
	stop := func() {
		once.Do(func() {
			close(done)
			_ = source.ReleaseRequestSlot(tenantID, resourceID)
		})
	}
	go func() {
		ticker := time.NewTicker(tenantRequestQuotaRenewInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := source.RenewRequestSlot(tenantID, resourceID); err != nil {
					cancel()
					return
				}
			case <-done:
				return
			}
		}
	}()
	return stop, nil
}

// acquire checks whether a request from keyID may proceed. It increments the
// concurrency counter and the RPM counter. The returned release function
// decrements the concurrency counter when the request ends. When the limit is
// exceeded the counters are not touched and ok is false.
func (g *admissionGate) acquire(keyID uint, maxConcurrent, maxRPM int, now time.Time) (release func(), ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if now.Unix()-g.lastSweep >= 60 {
		g.sweepLocked(now)
	}
	var c *atomic.Int64
	if maxConcurrent > 0 {
		c = g.counterLocked(keyID)
		if !reserve(c, int64(maxConcurrent)) {
			return nil, false
		}
	}
	if maxRPM > 0 {
		if !g.windowLocked(keyID).allow(maxRPM, now) {
			if c != nil {
				c.Add(-1)
			}
			return nil, false
		}
	}

	release = func() {}
	if c != nil {
		release = func() { c.Add(-1) }
	}
	return release, true
}

// reserve takes one slot from c while keeping it at or below max. A plain
// Load-then-Add would let every concurrent caller read the same pre-limit
// value and then all increment, admitting more than max at once.
func reserve(c *atomic.Int64, max int64) bool {
	for {
		cur := c.Load()
		if cur >= max {
			return false
		}
		if c.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

// sweepLocked forgets the state of keys that carry none: no request in
// flight and no window sample younger than the window itself. A zero
// counter and a window whose samples have all expired are exactly the
// state a key starts from, so forgetting loses nothing; keys whose limits
// were edited or revoked stop arriving and would otherwise pile up for
// the process's lifetime.
func (g *admissionGate) sweepLocked(now time.Time) {
	g.lastSweep = now.Unix()
	for id, c := range g.conns {
		if c.Load() != 0 {
			continue
		}
		if w, ok := g.windows[id]; ok && !w.idle(now) {
			continue
		}
		delete(g.conns, id)
		delete(g.windows, id)
	}
	// A key with only an RPM limit has no counter; its window is forgotten
	// on its own once every sample has aged out.
	for id, w := range g.windows {
		if _, tracked := g.conns[id]; !tracked && w.idle(now) {
			delete(g.windows, id)
		}
	}
}

func (g *admissionGate) counterLocked(keyID uint) *atomic.Int64 {
	c, ok := g.conns[keyID]
	if !ok {
		c = new(atomic.Int64)
		g.conns[keyID] = c
	}
	return c
}

func (g *admissionGate) windowLocked(keyID uint) *slidingWindow {
	w, ok := g.windows[keyID]
	if !ok {
		w = new(slidingWindow)
		g.windows[keyID] = w
	}
	return w
}

// idle reports whether the window's newest sample is at least a window
// old, so every slot is about to be cleared on the next allow anyway.
func (w *slidingWindow) idle(now time.Time) bool {
	return now.Unix()-w.lastSec >= 60
}

// allow advances the window to the current second, clears expired slots, and
// adds one if the limit has not been reached.
func (w *slidingWindow) allow(maxRPM int, now time.Time) bool {
	sec := now.Unix()
	if sec != w.lastSec {
		elapsed := sec - w.lastSec
		if elapsed >= 60 {
			for i := range w.slots {
				w.slots[i] = 0
			}
		} else {
			for i := int64(0); i < elapsed; i++ {
				idx := (w.lastSec + 1 + i) % 60
				w.slots[idx] = 0
			}
		}
		w.lastSec = sec
	}
	total := 0
	for _, n := range w.slots {
		total += n
	}
	if total >= maxRPM {
		return false
	}
	w.slots[sec%60]++
	return true
}
