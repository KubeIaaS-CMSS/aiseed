package app

import (
	"context"
	"time"
)

// eventRetentionLoop bounds the deployment event timeline. Events are history
// and are deliberately kept when their deployment is deleted, so this is what
// stops the table growing for the life of the installation. The bounds (180
// days / 50 GiB by default) are operator-tunable in settings.
//
// Each sweep also refreshes the query planner's statistics: the sweep is the
// one place that already writes in bulk, so the planner's view of the tables
// is updated on the same schedule instead of drifting for months.
func (a *App) eventRetentionLoop(ctx context.Context) {
	const interval = 6 * time.Hour
	sweep := func() {
		n, err := a.store.SweepEventRetention(ctx, time.Now())
		if err != nil {
			// What it removed before it stopped is kept; the next sweep goes on.
			if ctx.Err() != nil {
				a.log.Info("event retention sweep stopped with the server", "removed", n)
				return
			}
			a.log.Warn("event retention sweep failed", "removed", n, "err", err)
		} else if n > 0 {
			a.log.Info("event retention sweep", "removed", n)
		}
		// Audit retention is opt-in (0 keeps events forever). The sweep prunes
		// only the expired prefix of the chain and writes its own audit event.
		if pruned, err := a.store.SweepAuditRetention(time.Now()); err != nil {
			if ctx.Err() == nil {
				a.log.Warn("audit retention sweep failed", "removed", pruned.Deleted, "err", err)
			}
		} else if pruned.Deleted > 0 {
			a.log.Info("audit retention sweep", "removed", pruned.Deleted, "up_to_id", pruned.UpToID)
		}
		// A failed sweep still leaves the tables changed by everything else
		// since the last one.
		if err := a.store.OptimizeQueryPlanner(); err != nil {
			a.log.Warn("query planner statistics refresh failed", "err", err)
		}
	}
	sweep()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sweep()
		}
	}
}

func (a *App) staleLoop(ctx context.Context) {
	t := time.NewTicker(a.cfg.StaleCheckInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			// Nodes with a live session heartbeat within 90s stay online.
			_ = a.store.MarkStaleOffline(ctx, a.cfg.StaleAfter)
		}
	}
}
