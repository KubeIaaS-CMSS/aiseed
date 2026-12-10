package proxy

import (
	"sync"
	"sync/atomic"
	"time"
)

// admissionGate enforces per-token admission limits: a maximum number of
// concurrent in-flight requests and a maximum number of new requests per
// minute. Limits of zero mean no limit. The gate is in-memory and
// per-process; it does not persist and is not shared across instances.
type admissionGate struct {
	mu      sync.Mutex
	conns   map[uint]*atomic.Int64
	windows map[uint]*slidingWindow
}

// slidingWindow tracks request counts per second over a 60-second window.
type slidingWindow struct {
	mu       sync.Mutex
	slots    [60]int
	lastSec  int64
}

func newAdmissionGate() *admissionGate {
	return &admissionGate{conns: map[uint]*atomic.Int64{}, windows: map[uint]*slidingWindow{}}
}

// acquire checks whether a request from keyID may proceed. It increments the
// concurrency counter and the RPM counter. The returned release function
// decrements the concurrency counter when the request ends. When the limit is
// exceeded the counters are not touched and ok is false.
func (g *admissionGate) acquire(keyID uint, maxConcurrent, maxRPM int, now time.Time) (release func(), ok bool) {
	if maxConcurrent > 0 {
		c := g.counter(keyID)
		if c.Load() >= int64(maxConcurrent) {
			return nil, false
		}
		c.Add(1)
	}

	if maxRPM > 0 {
		w := g.window(keyID)
		if !w.allow(maxRPM, now) {
			if maxConcurrent > 0 {
				g.counter(keyID).Add(-1)
			}
			return nil, false
		}
	}

	release = func() {}
	if maxConcurrent > 0 {
		c := g.counter(keyID)
		release = func() { c.Add(-1) }
	}
	return release, true
}

func (g *admissionGate) counter(keyID uint) *atomic.Int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	c, ok := g.conns[keyID]
	if !ok {
		c = new(atomic.Int64)
		g.conns[keyID] = c
	}
	return c
}

func (g *admissionGate) window(keyID uint) *slidingWindow {
	g.mu.Lock()
	defer g.mu.Unlock()
	w, ok := g.windows[keyID]
	if !ok {
		w = new(slidingWindow)
		g.windows[keyID] = w
	}
	return w
}

// allow advances the window to the current second, clears expired slots, and
// adds one if the limit has not been reached.
func (w *slidingWindow) allow(maxRPM int, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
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
