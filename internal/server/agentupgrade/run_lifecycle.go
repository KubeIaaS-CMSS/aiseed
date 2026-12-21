package agentupgrade

import (
	"context"
	"time"
)

// beginRun recovers persisted stages before dispatching any work. Building
// a Service in New never changes attempts left by a stopped process.
func (s *Service) beginRun(context.Context) error {
	if err := s.st.RecoverAgentUpgrades(s.cfg.TargetVersion); err != nil {
		return err
	}
	return s.recoverArtifacts()
}

// endRun drops transient state after every attempt goroutine has ended.
func (s *Service) endRun() {
	s.holds.releaseAll()
	s.holds.forgetRequeues(nil)
	s.sharing.discard()
	s.oldVersion = nil
}

func (s *Service) beginRunUntil(ctx context.Context) bool {
	for {
		if ctx.Err() != nil {
			return false
		}
		if err := s.beginRun(ctx); err == nil {
			return true
		} else {
			s.cfg.Logger.Error("agent upgrade recovery failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(s.cfg.PollInterval):
		}
	}
}
