package app

import (
	"context"
	"time"
)

const tenantQuotaRecoveryInterval = time.Minute

// quotaRecoveryLoop closes the restart/timeout gap for pending tenant quota
// reservations. The store operation is idempotent and safe to run on every
// server generation.
func (a *App) quotaRecoveryLoop(ctx context.Context) {
	if a == nil || a.store == nil {
		return
	}
	sweep := func() {
		if count, err := a.store.SweepExpiredTenantReservations(time.Now().UTC()); err != nil {
			if a.log != nil {
				a.log.Warn("tenant quota recovery failed", "err", err)
			}
		} else if count > 0 {
			if a.log != nil {
				a.log.Info("tenant quota reservations recovered", "count", count)
			}
		}
	}
	sweep()
	ticker := time.NewTicker(tenantQuotaRecoveryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweep()
		}
	}
}
