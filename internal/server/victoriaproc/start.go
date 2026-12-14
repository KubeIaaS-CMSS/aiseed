package victoriaproc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// errAddrInUse marks the one startup failure that moves Start on to the next
// port. It exists as a sentinel because the binaries give no exit code for
// it: "address already in use" appears only on their stderr.
var errAddrInUse = errors.New("address already in use")

// spawn starts one child and wires its output and its waiter. The caller owns
// the returned generation and must decide what a failure means.
func (p *Proc) spawn(life context.Context, port int) (*generation, error) {
	p.mu.Lock()
	retention := p.opts.Retention
	exits := p.exits
	p.mu.Unlock()

	g := &generation{
		port:   port,
		exited: make(chan struct{}),
		stderr: &tailBuffer{},
		exits:  exits,
		life:   life,
	}
	cmd := exec.Command(p.opts.Binary, p.args(port, retention)...)
	cmd.Env = p.opts.Env
	cmd.SysProcAttr = childProcessAttrs()
	// Output goes through writers rather than pipes: exec then waits for the
	// copies inside Wait, so the stderr tail is complete by the time the
	// supervisor has to explain the exit.
	stdout := &lineWriter{p: p, stream: "stdout"}
	stderr := &lineWriter{p: p, tail: g.stderr, stream: "stderr"}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	g.cmd = cmd
	g.writers = []*lineWriter{stdout, stderr}
	started := make(chan error, 1)
	go func() {
		// Linux ties the parent-death signal to the thread that starts the
		// child. Keep that thread alive until this generation has been reaped.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := cmd.Start(); err != nil {
			started <- err
			return
		}
		started <- nil
		p.wait(g)
	}()
	if err := <-started; err != nil {
		return nil, fmt.Errorf("%s: could not start %s: %w", p.opts.Kind, p.opts.Binary, err)
	}

	p.mu.Lock()
	p.current = g
	p.port = port
	p.mu.Unlock()

	p.log.Info("victoria process started",
		"kind", p.opts.Kind, "pid", cmd.Process.Pid, "port", port, "retention", retentionArg(retention))
	return g, nil
}

// wait reaps the child and reports its exit to the lifecycle that spawned it.
// The report goes into the channel before exited closes, so a reader that
// only sees the closure can still collect the reason without racing.
func (p *Proc) wait(g *generation) {
	err := g.cmd.Wait()
	for _, w := range g.writers {
		w.flush()
	}
	select {
	case g.exits <- err:
	case <-g.life.Done():
	}
	close(g.exited)
}

// awaitHealth polls /health until it answers, the process dies, or the
// timeout expires.
func (p *Proc) awaitHealth(ctx context.Context, g *generation) error {
	url := "http://" + loopbackAddr(g.port) + "/health"
	deadline := time.NewTimer(p.opts.StartTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(healthInterval)
	defer tick.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-g.exited:
			var waitErr error
			select {
			case waitErr = <-g.exits:
			default:
			}
			return p.explainExit(g, waitErr)
		case <-deadline.C:
			return fmt.Errorf("%s: no answer on %s/health within %s",
				p.opts.Kind, loopbackAddr(g.port), p.opts.StartTimeout)
		case <-tick.C:
			if p.healthy(ctx, url) {
				return nil
			}
		}
	}
}

// explainExit turns a dead child into the reason Start reports. Reading the
// stderr text is deliberate and confined to this file: the binaries report a
// taken port as prose, with no structured signal to switch on
// (scripts/arch-constraints.md).
func (p *Proc) explainExit(g *generation, waitErr error) error {
	stderr := g.stderr.String()
	if strings.Contains(stderr, "address already in use") {
		return fmt.Errorf("%w (port %d)", errAddrInUse, g.port)
	}
	if waitErr == nil {
		waitErr = errors.New("exited")
	}
	if stderr == "" {
		return fmt.Errorf("%s exited during startup on port %d: %w", p.opts.Kind, g.port, waitErr)
	}
	return fmt.Errorf("%s exited during startup on port %d: %w; last output: %s",
		p.opts.Kind, g.port, waitErr, lastLine(stderr))
}

// terminate ends a generation that will not be used: SIGTERM so the binary
// flushes, SIGKILL when it does not.
func (p *Proc) terminate(g *generation) {
	if g.cmd.Process == nil {
		return
	}
	_ = g.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-g.exited:
	case <-time.After(p.opts.StopTimeout):
		_ = g.cmd.Process.Kill()
		<-g.exited
	}
}

func (p *Proc) healthy(ctx context.Context, url string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode == http.StatusOK
}

// lastLine keeps an error message one line long: the binaries log a lot, and
// only the final line explains the exit.
func lastLine(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	line := strings.TrimSpace(lines[len(lines)-1])
	if len(line) > 200 {
		line = line[:200] + "…"
	}
	return line
}
