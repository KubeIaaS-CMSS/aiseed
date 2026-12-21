//go:build linux

package victoriaproc

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const ownerHelperEnv = "VICTORIAPROC_OWNER_HELPER"

type ownedChild struct {
	PID     int
	Port    int
	Kind    string
	DataDir string
}

// This process stands in for serve, with both local Victoria children. The
// launching caller's OS thread really exits before readiness is published;
// parent-death ownership must belong to a thread held for the child's life.
func TestVictoriaOwnerProcess(t *testing.T) {
	if os.Getenv(ownerHelperEnv) != "1" {
		return
	}
	type result struct {
		children []ownedChild
		procs    []*Proc
		tid      int
		err      error
	}
	started := make(chan result, 1)
	var launch func()
	launch = func() {
		runtime.LockOSThread() // Deliberately exit without unlocking this caller.
		if syscall.Gettid() == os.Getpid() {
			// Go parks its main OS thread instead of exiting it. Reserve
			// that thread until a different thread has made this call.
			returned := make(chan struct{})
			go func() { launch(); close(returned) }()
			<-returned
			runtime.UnlockOSThread()
			return
		}
		r := result{tid: syscall.Gettid()}
		for _, kind := range []string{Metrics, Logs} {
			dir := filepath.Join(os.Getenv("VICTORIAPROC_OWNER_DIR"), kind)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				r.err = err
				break
			}
			opts := Options{Kind: kind, Binary: os.Args[0], DataDir: dir,
				Retention: 24 * time.Hour, Port: freePort(t), StartTimeout: 3 * time.Second,
				StopTimeout: 100 * time.Millisecond,
				Env:         append(os.Environ(), helperEnv+"=1", helperLock+"=1", helperIgnore+"=1")}
			p, err := Start(context.Background(), opts)
			if err != nil {
				r.err = err
				break
			}
			r.procs = append(r.procs, p)
			r.children = append(r.children, ownedChild{PID: p.current.cmd.Process.Pid, Port: p.Port(), Kind: kind, DataDir: dir})
		}
		started <- r
	}
	go launch()
	r := <-started
	defer func() {
		for _, p := range r.procs {
			stopNow(t, p)
		}
	}()
	if r.err != nil {
		t.Fatal(r.err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if !liveLinuxProcess(r.tid) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("launching caller's thread did not exit")
		}
		time.Sleep(time.Millisecond)
	}
	for _, child := range r.children {
		if !answersHealth(child.Port) {
			t.Fatalf("%s died when its launching caller's thread exited", child.Kind)
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(r.children); err != nil {
		t.Fatal(err)
	}
	if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	for _, p := range r.procs {
		if err := p.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOwnedChildrenDoNotOutliveTheServer(t *testing.T) {
	for _, forced := range []bool{false, true} {
		name := "stop"
		if forced {
			name = "server_sigkill"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestVictoriaOwnerProcess$")
			cmd.Env = append(os.Environ(), ownerHelperEnv+"=1", "VICTORIAPROC_OWNER_DIR="+t.TempDir())
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer stdin.Close()
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Process.Kill()
			var children []ownedChild
			decoder := json.NewDecoder(stdout)
			if err := decoder.Decode(&children); err != nil {
				remaining, _ := io.ReadAll(io.MultiReader(decoder.Buffered(), stdout))
				_ = cmd.Wait()
				t.Fatalf("owner readiness: %v; output: %s", err, remaining)
			}
			if len(children) != 2 {
				t.Fatalf("owner started %d children, want VM and VL", len(children))
			}
			defer func() {
				for _, child := range children {
					if liveLinuxProcess(child.PID) {
						_ = syscall.Kill(child.PID, syscall.SIGKILL)
					}
				}
			}()
			if forced {
				if err := cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
			} else if _, err := stdin.Write([]byte("stop\n")); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Wait(); err != nil && !forced {
				t.Fatal(err)
			}
			for _, child := range children {
				deadline := time.Now().Add(2 * time.Second)
				for liveLinuxProcess(child.PID) && time.Now().Before(deadline) {
					time.Sleep(10 * time.Millisecond)
				}
				if liveLinuxProcess(child.PID) {
					t.Fatalf("%s pid %d still owns its port and data after server exit", child.Kind, child.PID)
				}
				// Reopen the exact directory and port: an exited process or
				// adopted zombie must have released the actual storage lock.
				opts := Options{Kind: child.Kind, Binary: os.Args[0], DataDir: child.DataDir,
					Retention: 24 * time.Hour, Port: child.Port, PortTries: 1,
					StartTimeout: 3 * time.Second, StopTimeout: time.Second,
					Env: append(os.Environ(), helperEnv+"=1", helperLock+"=1")}
				p, err := Start(context.Background(), opts)
				if err != nil {
					t.Fatalf("same-directory reopen of %s: %v", child.Kind, err)
				}
				stopNow(t, p)
			}
		})
	}
}

func liveLinuxProcess(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return !os.IsNotExist(err)
	}
	_, fields, ok := strings.Cut(string(stat), ") ")
	return !ok || (!strings.HasPrefix(fields, "Z ") && !strings.HasPrefix(fields, "X "))
}
