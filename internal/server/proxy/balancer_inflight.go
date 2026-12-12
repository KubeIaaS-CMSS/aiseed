package proxy

import (
	"context"

	"aiseed.ai/aiseed/internal/server/priority"
)

// admission is what the request being routed brings to a pick: the value of
// the class it runs at (priority.Class.Value, larger is more important), and
// whether it asked to be refused rather than wait when no replica has a free
// run slot for it (busy_reject.go). The lease taken for it holds that value
// until released.
type admission struct {
	priority   int
	rejectBusy bool
	// routingOnly keeps CPU-only auxiliary requests out of generation slots.
	routingOnly bool
}

// admissionFrom is the request's admission: the class the gateway decided
// for it (decidePriority), and the neutral value when none was decided.
func admissionFrom(ctx context.Context) admission {
	_, routingOnly := ctx.Value(auxiliaryAdmissionKey{}).(struct{})
	if decided, ok := ctx.Value(priorityDecisionKey{}).(priority.Decision); ok {
		return admission{priority: decided.Class.Value, routingOnly: routingOnly}
	}
	return admission{routingOnly: routingOnly}
}

type auxiliaryAdmissionKey struct{}

func withAuxiliaryAdmission(ctx context.Context) context.Context {
	return context.WithValue(ctx, auxiliaryAdmissionKey{}, struct{}{})
}

// priorityCount is how many leases of one priority value an instance holds.
type priorityCount struct {
	value, leases int
}

// inflightCounts keeps routing load in total and generation occupancy in
// running and byValue. CPU-only auxiliary requests hold routing leases only.
// An instance holds leases of a few values at a
// time (one per class in use), so they are a short list kept without the
// values no lease holds.
type inflightCounts struct {
	total   int
	running int
	byValue []priorityCount
}

func (c *inflightCounts) add(value int, routingOnly bool) {
	c.total++
	if routingOnly {
		return
	}
	c.running++
	for i := range c.byValue {
		if c.byValue[i].value == value {
			c.byValue[i].leases++
			return
		}
	}
	c.byValue = append(c.byValue, priorityCount{value: value, leases: 1})
}

// remove gives back one lease of value; one never added is ignored.
func (c *inflightCounts) remove(value int, routingOnly bool) {
	if routingOnly {
		c.total--
		return
	}
	for i := range c.byValue {
		if c.byValue[i].value != value {
			continue
		}
		c.total--
		c.running--
		if c.byValue[i].leases--; c.byValue[i].leases == 0 {
			c.byValue = append(c.byValue[:i], c.byValue[i+1:]...)
		}
		return
	}
}

// atLeast is how many of the leases are held by requests of priority value
// or above: those a request of value waits behind, since the engine runs a
// lower one after it.
func (c *inflightCounts) atLeast(value int) int {
	n := 0
	for _, count := range c.byValue {
		if count.value >= value {
			n += count.leases
		}
	}
	return n
}

// take leases c for adm; the caller holds b.mu.
func (b *balancer) take(c candidate, adm admission) *lease {
	b.state(c.instanceUUID).inflight.add(adm.priority, adm.routingOnly)
	l := &lease{c: c, priority: adm.priority, routingOnly: adm.routingOnly}
	l.releaseFn = func(o attemptOutcome) { b.release(l, o) }
	return l
}
