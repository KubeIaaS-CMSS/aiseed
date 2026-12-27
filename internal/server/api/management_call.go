package api

import (
	"context"
	"net/http"
	"time"

	"aiseed.ai/aiseed/internal/server/bus"
)

// watchManagementCall guards a blocking call or agent stream. The final check
// also covers a revocation racing with completion or a dropped notification.
func (a *apiHandlers) watchManagementCall(ctx context.Context, r *http.Request, check func() bool, topics ...string) (context.Context, func(), func() bool) {
	ctx, cancel := context.WithCancel(ctx)
	allowed := func() bool {
		return ctx.Err() == nil && a.managementStreamAllowed(r, false) && (check == nil || check())
	}
	var changes <-chan bus.Event
	var subClose = func() {}
	if a.d.Bus != nil {
		sub := a.d.Bus.Subscribe(8, append(topics, "management-session")...)
		changes = sub.C()
		subClose = sub.Close
	}
	if !allowed() {
		cancel()
		subClose()
		return ctx, func() {}, allowed
	}
	done := make(chan struct{})
	ticker := time.NewTicker(streamAuthRecheck)
	go func() {
		defer close(done)
		defer ticker.Stop()
		defer subClose()
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case _, open := <-changes:
				if !open {
					return
				}
			case <-ticker.C:
			}
			if !allowed() {
				return
			}
		}
	}()
	return ctx, func() { cancel(); <-done }, allowed
}
