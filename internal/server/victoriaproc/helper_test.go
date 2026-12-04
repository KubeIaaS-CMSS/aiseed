package victoriaproc

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The child these tests supervise is the test binary itself, re-executed with
// the VM/VL command line: TestMain turns it into a minimal stand-in server.
// That keeps the suite hermetic — no VM binary, no network — while still
// exercising a real process, a real port bind and real signals.
const (
	helperEnv     = "VICTORIAPROC_HELPER"
	helperStarts  = "VICTORIAPROC_HELPER_STARTS"
	helperIgnore  = "VICTORIAPROC_HELPER_IGNORE_TERM"
	helperCrashMS = "VICTORIAPROC_HELPER_CRASH_AFTER_MS"
)

func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) == "1" {
		runHelper()
		return
	}
	// Production timings are seconds; the tests observe the behaviour rather
	// than wait for it.
	healthInterval = 10 * time.Millisecond
	restartBackoffMin = 20 * time.Millisecond
	restartBackoffMax = 200 * time.Millisecond
	os.Exit(m.Run())
}

// runHelper stands in for the VM/VL binary: it serves /health on the address
// it was handed and fails the way the real ones do when the port is taken.
func runHelper() {
	addr := ""
	for _, arg := range os.Args[1:] {
		if rest, ok := strings.CutPrefix(arg, "-httpListenAddr="); ok {
			addr = rest
		}
	}
	if addr == "" {
		fmt.Fprintln(os.Stderr, "missing -httpListenAddr")
		os.Exit(2)
	}
	if path := os.Getenv(helperStarts); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			fmt.Fprintln(f, strings.Join(os.Args[1:], " "))
			_ = f.Close()
		}
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		// The real binaries print this and exit non-zero; Start recognises it.
		fmt.Fprintf(os.Stderr, "cannot start http server at %q: %v\n", addr, err)
		os.Exit(1)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	server := &http.Server{Handler: mux}
	go func() { _ = server.Serve(listener) }()

	if ms := os.Getenv(helperCrashMS); ms != "" {
		if n, err := strconv.Atoi(ms); err == nil {
			time.AfterFunc(time.Duration(n)*time.Millisecond, func() { os.Exit(3) })
		}
	}
	if os.Getenv(helperIgnore) == "1" {
		signal.Ignore(syscall.SIGTERM)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	<-stop
	os.Exit(0)
}
