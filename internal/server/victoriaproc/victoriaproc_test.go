package victoriaproc

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestStartServesHealthAndPassesTheCommandLine(t *testing.T) {
	starts := filepath.Join(t.TempDir(), "starts")
	t.Setenv(helperStarts, starts)
	opts := newOptions(t, nil)

	p, err := Start(context.Background(), opts)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer stopNow(t, p)

	if got, want := p.Endpoint(), "http://"+loopbackAddr(p.Port()); got != want {
		t.Fatalf("Endpoint = %q, want %q", got, want)
	}
	if !answersHealth(p.Port()) {
		t.Fatalf("no /health answer on port %d", p.Port())
	}
	lines := startLines(t, starts)
	if len(lines) != 1 {
		t.Fatalf("starts = %v, want exactly one", lines)
	}
	want := []string{
		"-storageDataPath=" + opts.DataDir,
		"-retentionPeriod=30d",
		"-httpListenAddr=" + loopbackAddr(p.Port()),
	}
	if got := strings.Fields(lines[0]); !reflect.DeepEqual(got, want) {
		t.Fatalf("child args = %v, want %v", got, want)
	}
}

// A port someone else holds must move the start to the next one instead of
// failing: the binaries report that condition only on stderr.
func TestStartWalksPastATakenPort(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	taken := busy.Addr().(*net.TCPAddr).Port

	opts := newOptions(t, func(o *Options) { o.Port = taken })
	p, err := Start(context.Background(), opts)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer stopNow(t, p)

	if p.Port() == taken {
		t.Fatalf("Start kept the taken port %d", taken)
	}
	if !answersHealth(p.Port()) {
		t.Fatalf("the port it moved to (%d) does not answer /health", p.Port())
	}
}

func TestStartReportsAMissingBinary(t *testing.T) {
	opts := newOptions(t, func(o *Options) {
		o.Binary = filepath.Join(o.DataDir, "victoria-metrics")
	})
	if _, err := Start(context.Background(), opts); err == nil || !strings.Contains(err.Error(), "could not start") {
		t.Fatalf("Start = %v, want a start failure naming the binary", err)
	}
}

func TestStartRejectsRetentionBelowTheBinariesFloor(t *testing.T) {
	opts := newOptions(t, func(o *Options) { o.Retention = time.Hour })
	_, err := Start(context.Background(), opts)
	if err == nil || !strings.Contains(err.Error(), "24h0m0s") {
		t.Fatalf("Start = %v, want the 24h floor to be named", err)
	}
}

func TestRestartKeepsThePortAndAppliesTheNewRetention(t *testing.T) {
	starts := filepath.Join(t.TempDir(), "starts")
	t.Setenv(helperStarts, starts)
	opts := newOptions(t, nil)

	p, err := Start(context.Background(), opts)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer stopNow(t, p)
	port := p.Port()

	if err := p.RestartWith(context.Background(), 7*24*time.Hour, opts.MinFreeDiskSpaceBytes, opts.ExtraArgs); err != nil {
		t.Fatalf("RestartWith: %v", err)
	}
	if p.Port() != port {
		t.Fatalf("RestartWith moved the endpoint from port %d to %d", port, p.Port())
	}
	if got := p.Retention(); got != 7*24*time.Hour {
		t.Fatalf("Retention = %s, want 168h", got)
	}
	if !answersHealth(p.Port()) {
		t.Fatalf("no /health answer after the restart")
	}
	lines := startLines(t, starts)
	if len(lines) != 2 {
		t.Fatalf("starts = %v, want the initial run and the restart", lines)
	}
	if !strings.Contains(lines[1], "-retentionPeriod=7d") {
		t.Fatalf("restart args = %q, want -retentionPeriod=7d", lines[1])
	}
}

func TestSuperviseRestartsACrashedProcess(t *testing.T) {
	starts := filepath.Join(t.TempDir(), "starts")
	t.Setenv(helperStarts, starts)
	t.Setenv(helperCrashMS, "300")
	opts := newOptions(t, nil)

	p, err := Start(context.Background(), opts)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer stopNow(t, p)
	port := p.Port()
	if !answersHealth(port) {
		t.Fatal("the first generation is not healthy")
	}

	waitFor(t, 5*time.Second, func() bool {
		return len(startLines(t, starts)) >= 2 && answersHealth(port)
	}, "the crashed process was not restarted on the same port")
}

func TestStopKillsAProcessThatIgnoresSIGTERM(t *testing.T) {
	t.Setenv(helperIgnore, "1")
	opts := newOptions(t, func(o *Options) { o.StopTimeout = 200 * time.Millisecond })

	p, err := Start(context.Background(), opts)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	port := p.Port()

	started := time.Now()
	if err := p.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if elapsed := time.Since(started); elapsed < opts.StopTimeout || elapsed > 3*time.Second {
		t.Fatalf("Stop took %s; a child ignoring SIGTERM must survive until the %s kill deadline", elapsed, opts.StopTimeout)
	}
	if answersHealth(port) {
		t.Fatalf("the child still answers on port %d after Stop", port)
	}
}

func TestStopIsIdempotentAndClearsTheEndpoint(t *testing.T) {
	opts := newOptions(t, nil)
	p, err := Start(context.Background(), opts)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := p.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if got := p.Endpoint(); got != "" {
		t.Fatalf("Endpoint after Stop = %q, want empty", got)
	}
	if err := p.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
}

func TestRetentionArg(t *testing.T) {
	for _, tc := range []struct {
		in   time.Duration
		want string
	}{
		{24 * time.Hour, "1d"},
		{30 * 24 * time.Hour, "30d"},
		{365 * 24 * time.Hour, "365d"},
		{36 * time.Hour, "36h"},
		{90 * time.Minute, "90m"},
	} {
		if got := retentionArg(tc.in); got != tc.want {
			t.Errorf("retentionArg(%s) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// newOptions points a Proc at the helper stand-in instead of a real binary.
func newOptions(t *testing.T, mutate func(*Options)) Options {
	t.Helper()
	t.Setenv(helperEnv, "1")
	opts := Options{
		Kind:         Metrics,
		Binary:       os.Args[0],
		DataDir:      t.TempDir(),
		Retention:    30 * 24 * time.Hour,
		Port:         freePort(t),
		StartTimeout: 5 * time.Second,
		StopTimeout:  2 * time.Second,
	}
	if mutate != nil {
		mutate(&opts)
	}
	return opts
}

func stopNow(t *testing.T, p *Proc) {
	t.Helper()
	if err := p.Stop(context.Background()); err != nil {
		t.Errorf("Stop: %v", err)
	}
}

// healthClient ignores the proxy environment, exactly as the package does.
var healthClient = &http.Client{
	Timeout:   time.Second,
	Transport: &http.Transport{Proxy: nil},
}

func answersHealth(port int) bool {
	resp, err := healthClient.Get("http://" + loopbackAddr(port) + "/health")
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

func startLines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read %s: %v", path, err)
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func waitFor(t *testing.T, timeout time.Duration, ok func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal(msg)
}
