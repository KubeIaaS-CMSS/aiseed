package victoriaproc

import (
	"context"
	"time"
)

// supervise keeps the process alive. A child that dies is restarted with
// exponential backoff; the backoff drops back to its minimum once a restart
// stays healthy, so a process that fails once a day does not creep up to the
// maximum wait.
//
// An unreachable port during downtime is retried on the same port instead of
// walking to the next one: the endpoint has already been handed to tsdbvm or
// logsvl, and moving it behind their back would leave them writing to a
// closed port.
func (p *Proc) supervise(life context.Context, exits <-chan error) {
	defer func() {
		p.mu.Lock()
		p.supervising = false
		p.mu.Unlock()
		close(p.done)
	}()

	backoff := restartBackoffMin
	for {
		select {
		case <-life.Done():
			return
		case err := <-exits:
			p.log.Warn("victoria process exited; restarting",
				"kind", p.opts.Kind, "err", err, "backoff", backoff)
		}
		for {
			if !p.sleep(life, backoff) {
				return
			}
			backoff = min(backoff*2, restartBackoffMax)
			if err := p.respawn(life); err != nil {
				p.log.Error("victoria process did not come back", "kind", p.opts.Kind, "err", err)
				continue
			}
			backoff = restartBackoffMin
			break
		}
	}
}

// respawn starts the process again on the port it had and waits for /health.
func (p *Proc) respawn(life context.Context) error {
	g, err := p.spawn(life, p.Port())
	if err != nil {
		return err
	}
	if err := p.awaitHealth(life, g); err != nil {
		p.terminate(g)
		return err
	}
	return nil
}

// sleep waits, unless the lifecycle ends first.
func (p *Proc) sleep(life context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-life.Done():
		return false
	}
}
