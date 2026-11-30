package app

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/distribution"
	"aiseed.ai/aiseed/internal/server/reporting"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/usagereport"
	"aiseed.ai/aiseed/internal/server/uxstore"
)

// The daily report and notice bell live in reporting; the app keeps the
// assembly names and the private field names its tests construct with.
type usageReporter struct {
	store       *store.Store
	ux          *uxstore.Store
	settings    *serverSettings
	sender      *usagereport.Sender
	log         *slog.Logger
	now         func() time.Time
	onlineNodes func() int
	kick        chan struct{}
	once        sync.Once
	inner       *reporting.UsageReporter
}

func (u *usageReporter) impl() *reporting.UsageReporter {
	u.once.Do(func() {
		// No counters field here: reporting.UsageReporter owns its Counters, and
		// copying that struct would copy the mutex inside it. Callers that count
		// go through Counters(), which hands out the inner one.
		u.inner = &reporting.UsageReporter{Store: u.store, UX: u.ux, Settings: u.settings, Sender: u.sender, Log: u.log, Now: u.now,
			OnlineNodes: u.onlineNodes, Kick: u.kick}
	})
	return u.inner
}

func (u *usageReporter) Counters() *usagereport.Counters             { return u.impl().Counters() }
func (u *usageReporter) Status() dto.UsageReportStatus               { return u.impl().Status() }
func (u *usageReporter) SetEnabled(on bool) error                    { return u.impl().SetEnabled(on) }
func (u *usageReporter) Preview(ctx context.Context) ([]byte, error) { return u.impl().Preview(ctx) }
func (u *usageReporter) Run(ctx context.Context)                     { u.impl().Run(ctx) }

type noticeService struct {
	store      *store.Store
	client     func() *distribution.Client
	settings   *serverSettings
	log        *slog.Logger
	now        func() time.Time
	started    time.Time
	refreshing *atomic.Bool
	once       sync.Once
	inner      *reporting.NoticeService
}

func (n *noticeService) impl() *reporting.NoticeService {
	n.once.Do(func() {
		n.inner = &reporting.NoticeService{Store: n.store, Client: n.client, Settings: n.settings, Log: n.log, Now: n.now, Started: n.started}
		n.refreshing = &n.inner.Refreshing
	})
	return n.inner
}

func (n *noticeService) fetch(ctx context.Context) { n.impl().Fetch(ctx) }

func (n *noticeService) Refresh()                                 { n.impl().Refresh() }
func (n *noticeService) Run(ctx context.Context)                  { n.impl().Run(ctx) }
func (n *noticeService) List(userID uint) (dto.NoticeList, error) { return n.impl().List(userID) }
func (n *noticeService) MarkRead(userID uint, ids []string) error {
	return n.impl().MarkRead(userID, ids)
}

func newImprovementProgram(st *store.Store, ux *uxstore.Store, settings *serverSettings, channel *distribution.Client, log *slog.Logger, onlineNodes func() int) (*usageReporter, *noticeService) {
	usage, notices := reporting.New(st, ux, settings, channel, log, onlineNodes)
	return &usageReporter{store: usage.Store, ux: usage.UX, settings: settings, sender: usage.Sender, log: usage.Log,
			now: usage.Now, onlineNodes: usage.OnlineNodes},
		&noticeService{store: notices.Store, client: notices.Client, settings: settings, log: notices.Log,
			now: notices.Now, started: notices.Started}
}

const usageIdle = reporting.IdleInterval

func (u *usageReporter) tick(ctx context.Context) time.Duration { return u.impl().Tick(ctx) }
func (u *usageReporter) build(ctx context.Context, day, now time.Time, counts map[string][]usagereport.Count) (*usagereport.Report, error) {
	return u.impl().Build(ctx, day, now, counts)
}
