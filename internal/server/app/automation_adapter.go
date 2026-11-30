package app

import (
	"context"
	"log/slog"
	"time"

	"aiseed.ai/aiseed/internal/server/automation"
	"aiseed.ai/aiseed/internal/server/automationadapter"
	"aiseed.ai/aiseed/internal/server/lifecycle"
	"aiseed.ai/aiseed/internal/server/placewait"
	"aiseed.ai/aiseed/internal/server/planning"
	"aiseed.ai/aiseed/internal/server/proxy"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/yieldpolicy"
)

// The automation and residency adapters live in their own package; these
// wrappers keep the app assembly and its tests on the original names.
type automationAdapter struct {
	store  *store.Store
	acct   *proxy.Accountant
	host   planning.HostMemory
	scale  func(deploymentID uint, role string, replicas int) error
	waits  *placewait.Registry
	orders *lifecycle.Orders
	log    *slog.Logger
	now    func() time.Time
}

func (a *automationAdapter) impl() *automationadapter.Adapter {
	return &automationadapter.Adapter{Store: a.store, Acct: a.acct, Host: a.host, Scale: a.scale, Waits: a.waits, Orders: a.orders, Log: a.log, Now: a.now}
}

func (a *automationAdapter) Schedules() ([]automation.Schedule, error) { return a.impl().Schedules() }
func (a *automationAdapter) WaitingWakes() ([]automation.WaitingWake, error) {
	return a.impl().WaitingWakes()
}
func (a *automationAdapter) Sleep(id uint, level int, held bool) (int, error) {
	return a.impl().Sleep(id, level, held)
}
func (a *automationAdapter) Wake(id uint, held bool) (automation.WakeResult, error) {
	return a.impl().Wake(id, held)
}
func (a *automationAdapter) WakeWaiting(id uint, uuids []string) ([]string, error) {
	return a.impl().WakeWaiting(id, uuids)
}
func (a *automationAdapter) EndWaiting(id uint, uuids []string) error {
	return a.impl().EndWaiting(id, uuids)
}
func (a *automationAdapter) ScaleReplicas(id uint, role string, replicas int) error {
	return a.impl().ScaleReplicas(id, role, replicas)
}
func (a *automationAdapter) MarkFired(id uint, at time.Time) error { return a.impl().MarkFired(id, at) }
func (a *automationAdapter) Record(id uint, code string, params map[string]any) {
	a.impl().Record(id, code, params)
}
func (a *automationAdapter) notForPlacement(dep *store.Deployment, sleepers []store.Instance) (free, held []store.Instance) {
	return a.impl().NotForPlacement(dep, sleepers)
}

type residencyAdapter struct {
	store  *store.Store
	proxy  *proxy.Proxy
	acct   *proxy.Accountant
	host   planning.HostMemory
	waits  *placewait.Registry
	orders *lifecycle.Orders
	now    func() time.Time
}

func (a *residencyAdapter) impl() *automationadapter.Residency {
	return &automationadapter.Residency{Store: a.store, Proxy: a.proxy, Acct: a.acct, Host: a.host, Waits: a.waits, Orders: a.orders, Now: a.now}
}

func (a *residencyAdapter) Waiters() ([]automation.Waiter, error)       { return a.impl().Waiters() }
func (a *residencyAdapter) Settling(id uint) bool                       { return a.impl().Settling(id) }
func (a *residencyAdapter) Wakeable(id uint) (yieldpolicy.Policy, bool) { return a.impl().Wakeable(id) }
func (a *residencyAdapter) Blocking(id uint) (automation.Blocking, error) {
	return a.impl().Blocking(id)
}
func (a *residencyAdapter) Activity(id uint) automation.Activity { return a.impl().Activity(id) }
func (a *residencyAdapter) Yield(id uint, instances []string, abort bool) (int, error) {
	return a.impl().Yield(id, instances, abort)
}
func (a *residencyAdapter) Drain(id uint, instances []string, on bool) {
	a.impl().Drain(id, instances, on)
}
func (a *residencyAdapter) InstancesInFlight(instances []string) int {
	return a.impl().InstancesInFlight(instances)
}
func (a *residencyAdapter) AwakeSince(id uint, instances []string, within time.Duration) (time.Time, bool) {
	return a.impl().AwakeSince(id, instances, within)
}
func (a *residencyAdapter) Preempted() ([]automation.Preemption, error) { return a.impl().Preempted() }

func runAutomation(ctx context.Context, st *store.Store, px *proxy.Proxy, acct *proxy.Accountant, host planning.HostMemory, scale func(uint, string, int) error, waits *placewait.Registry, orders *lifecycle.Orders, log *slog.Logger) {
	automationadapter.Run(ctx, st, px, acct, host, scale, waits, orders, log)
}

func wakeHeldBy(px *proxy.Proxy) func() map[uint]int { return automationadapter.WakeHeldBy(px) }
