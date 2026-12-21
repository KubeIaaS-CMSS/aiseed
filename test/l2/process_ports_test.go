//go:build multiproc

package l2

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/filelock"
)

// Keep control-plane ports outside the OS ephemeral pool used by the HTTP
// fixtures and outgoing connections. A lease remains held across server
// restarts and until test cleanup, including the gap before the child binds.
func freePort(t *testing.T) string {
	t.Helper()
	return freeProcessPort(t, filepath.Join(os.TempDir(), fmt.Sprintf("aiseed-l2-ports-%d", os.Getuid())))
}

func freeProcessPort(t *testing.T, directory string) string {
	t.Helper()
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	for port := 8800; port < 28000; port += 2 {
		release, err := filelock.Acquire(filepath.Join(directory, strconv.Itoa(port)+".lock"))
		if errors.Is(err, filelock.ErrBusy) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		listener, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err != nil {
			if closeErr := release(); closeErr != nil {
				t.Fatal(errors.Join(err, closeErr))
			}
			if errors.Is(err, syscall.EADDRINUSE) {
				continue
			}
			t.Fatal(err)
		}
		if err := listener.Close(); err != nil {
			t.Fatal(errors.Join(err, release()))
		}
		t.Cleanup(func() {
			if err := release(); err != nil {
				t.Errorf("release process port %d: %v", port, err)
			}
		})
		return strconv.Itoa(port)
	}
	t.Fatal("no available process test port in 8800, 8802, ... 27998")
	return ""
}

func TestProcessPortAllocationUsesTheDocumentedRange(t *testing.T) {
	port, err := strconv.Atoi(freePort(t))
	if err != nil {
		t.Fatal(err)
	}
	if port < 8800 || port >= 28000 || port%2 != 0 {
		t.Fatalf("process fixture port %d must follow 8800, 8802, ... below the ephemeral range", port)
	}
}

func TestProcessPortAllocationSkipsOccupiedListeners(t *testing.T) {
	port := freePort(t)
	listener, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
	})
	// A distinct lease directory cannot see the first allocation's file lock;
	// it must still respect the real listening socket.
	other := freeProcessPort(t, t.TempDir())
	if other == port {
		t.Fatal("allocated a port with an existing listener")
	}
}

func TestProcessPortLeaseAcrossProcesses(t *testing.T) {
	directory := os.Getenv("AISEED_L2_PORT_LEASE_DIRECTORY")
	if directory != "" {
		port := freeProcessPort(t, directory)
		if err := os.WriteFile(filepath.Join(directory, "allocated"), []byte(port), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		return
	}
	directory = t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProcessPortLeaseAcrossProcesses$")
	command.Env = append(os.Environ(), "AISEED_L2_PORT_LEASE_DIRECTORY="+directory)
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	input, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(errors.Join(err, input.Close()))
	}
	done := make(chan struct{})
	var waitErr error
	go func() { waitErr = command.Wait(); close(done) }()
	t.Cleanup(func() {
		if err := input.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Error(err)
		}
		cancel()
		<-done
	})
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	var childPort string
	for childPort == "" {
		raw, err := os.ReadFile(filepath.Join(directory, "allocated"))
		if err == nil {
			childPort = string(raw)
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if childPort != "" {
			break
		}
		select {
		case <-done:
			t.Fatalf("port helper exited before allocation: %v\n%s", waitErr, output.String())
		case <-deadline.C:
			t.Fatal("port helper did not publish its allocation")
		case <-tick.C:
		}
	}
	// No socket has been bound by the child. A separate process must respect
	// its reservation anyway, and the kernel port remains ready for its server.
	listener, err := net.Listen("tcp", "127.0.0.1:"+childPort)
	if err != nil {
		t.Fatal(err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if parentPort := freeProcessPort(t, directory); parentPort == childPort {
		t.Fatal("a second process reused the reserved port before server start")
	}
	lockPath := filepath.Join(directory, childPort+".lock")
	if release, err := filelock.Acquire(lockPath); !errors.Is(err, filelock.ErrBusy) {
		if release != nil {
			if closeErr := release(); closeErr != nil {
				t.Error(closeErr)
			}
		}
		t.Fatalf("child port lease was not held: %v", err)
	}
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		if waitErr != nil {
			t.Fatalf("port helper: %v\n%s", waitErr, output.String())
		}
	case <-deadline.C:
		t.Fatal("port helper did not exit after its lifetime ended")
	}
	release, err := filelock.Acquire(lockPath)
	if err != nil {
		t.Fatalf("completed helper retained its port lease: %v", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
}
