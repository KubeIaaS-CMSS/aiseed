package proxy

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
)

// operationalValue reads one series' value out of an exposition, for the
// single-sample series these tests assert on.
func operationalValue(t *testing.T, out, series, labels string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, series) {
			continue
		}
		if labels != "" && !strings.Contains(line, labels) {
			continue
		}
		if _, value, ok := strings.Cut(line, " "); ok {
			return value
		}
	}
	t.Fatalf("series %s%s is not in the exposition:\n%s", series, labels, out)
	return ""
}

// operationalSampleValue is a sample's value the way the exposition renders it.
func operationalSampleValue(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }

// The entrance's own load: the live table counts what it holds, on add and on
// remove, and the exposition renders that count.
func TestOperationalSamplesCountInflight(t *testing.T) {
	p := &Proxy{}
	live := &p.live
	first := &liveRequest{deploymentID: 1}
	second := &liveRequest{deploymentID: 2}
	live.add(first)
	live.add(second)
	if got := live.count(); got != 2 {
		t.Fatalf("count after two adds = %d, want 2", got)
	}
	live.remove(first)
	// Removing a request the table no longer holds (a reply that ends twice)
	// must not take the count below what it holds.
	live.remove(first)
	if got := live.count(); got != 1 {
		t.Fatalf("count after removing one of two = %d, want 1", got)
	}

	for _, s := range p.operationalSamples() {
		if s.Metric == metricInflightRequests {
			if got := operationalSampleValue(s.Value); got != "1" {
				t.Fatalf("inflight sample = %q, want 1", got)
			}
			return
		}
	}
	t.Fatal("the exposition carries no inflight sample")
}

// A request held for a sleeping deployment is entrance pressure too: the
// exposition reports both the depth and the bound it is measured against.
func TestOperationalSamplesCountHeldRequests(t *testing.T) {
	hold := newWakeHold()
	req, _, ok := hold.enter(7)
	if !ok {
		t.Fatal("enter refused a request with nothing held")
	}
	defer hold.leave(7, req)

	out := renderOperational(t, &Proxy{hold: hold})
	if got := operationalValue(t, out, metricWakeHeldRequests, ""); got != "1" {
		t.Fatalf("wake held = %s, want 1", got)
	}
	if got := operationalValue(t, out, metricWakeHeldLimit, ""); got != "4096" {
		t.Fatalf("wake held limit = %s, want the wakeHoldTotal bound", got)
	}
}

// A spooled body is counted by the reason it left memory, with its bytes, so
// the operator can tell "these requests are big" from "this process is out of
// memory budget".
func TestOperationalSamplesCountSpooledBodies(t *testing.T) {
	beforeCount, beforeBytes := spooled.threshold.Load(), spooled.thresholdByte.Load()
	// The counters are process-wide (the spool is), so the assertion is a
	// delta: other tests in this package spill bodies too.
	big := bytes.Repeat([]byte("x"), bodyMemoryThreshold+1)
	body, err := newReplayBody(big, 0)
	if err != nil {
		t.Fatalf("newReplayBody: %v", err)
	}
	_ = body.Close()

	out := renderOperational(t, &Proxy{})
	if got := operationalValue(t, out, metricBodySpooled, `reason="threshold"`); got == "0" {
		t.Fatalf("threshold spills are not in the exposition:\n%s", out)
	}
	if got, want := spooled.threshold.Load(), beforeCount+1; got != want {
		t.Fatalf("threshold spills = %d, want %d", got, want)
	}
	if got, want := spooled.thresholdByte.Load(), beforeBytes+uint64(len(big)); got != want {
		t.Fatalf("threshold spill bytes = %d, want %d", got, want)
	}
	// Both reasons are rendered even at zero, so a rule can assert one is zero
	// rather than merely absent.
	if got := operationalValue(t, out, metricBodySpooled, `reason="budget"`); got != "0" {
		t.Fatalf("budget spills = %s, want an explicit 0", got)
	}
}

// Without a routing snapshot the gateway can answer nothing: the exposition
// says so, and says how big the table it does not have would be.
func TestOperationalSamplesReportNoRouting(t *testing.T) {
	out := renderOperational(t, &Proxy{})
	if got := operationalValue(t, out, metricRoutingLoaded, ""); got != "0" {
		t.Fatalf("routing loaded = %s, want 0 without a table", got)
	}
	if got := operationalValue(t, out, metricRouteTargets, ""); got != "0" {
		t.Fatalf("route targets = %s, want 0", got)
	}
}

// renderOperational renders the operational series through the exposition, so
// the test sees what a scraper sees - types and labels included.
func renderOperational(t *testing.T, p *Proxy) string {
	t.Helper()
	var buf bytes.Buffer
	if err := writePrometheusText(&buf, p.operationalSamples()); err != nil {
		t.Fatalf("writePrometheusText: %v", err)
	}
	return buf.String()
}
