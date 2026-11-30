package reporting

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"aiseed.ai/aiseed/internal/server/api"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/distribution"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/version"
)

// Notices are fetched from the distribution channel with the update check
// (ADR 0040: same sources, same occasions, same switch), and every
// noticesBackground while automatic checks are on, so an installation nobody
// signs in to still logs a security advisory that applies to it.
const (
	noticesTTL        = time.Hour
	noticesFailedTTL  = 5 * time.Minute
	noticesBackground = 6 * time.Hour
	noticesTimeout    = time.Minute
	// noticeVendorsTTL bounds how stale the fleet's vendors may be when
	// notices are matched; the bell asks on every console page.
	noticeVendorsTTL = time.Minute
)

// NoticeService serves the console's notice bell.
type NoticeService struct {
	Store    *store.Store
	Client   func() *distribution.Client
	Settings Settings
	Log      *slog.Logger
	Now      func() time.Time
	// started dates a notice that has no starts_at of its own.
	Started time.Time

	Refreshing atomic.Bool

	Mu        sync.Mutex
	Notices   []distribution.Notice
	FetchedAt time.Time
	Failed    bool
	Logged    map[string]bool
	Vendors   []string
	VendorsAt time.Time
}

var _ api.Notices = (*NoticeService)(nil)

// Refresh fetches the notices in the background unless they are fresh or a
// fetch is already running.
func (n *NoticeService) Refresh() {
	n.Mu.Lock()
	ttl := noticesTTL
	if n.Failed {
		ttl = noticesFailedTTL
	}
	fresh := !n.FetchedAt.IsZero() && n.Now().Sub(n.FetchedAt) < ttl
	n.Mu.Unlock()
	if fresh || !n.Refreshing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer n.Refreshing.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), noticesTimeout)
		defer cancel()
		n.Fetch(ctx)
	}()
}

// Run refreshes the notices every noticesBackground while automatic update
// checks are on, until ctx ends.
func (n *NoticeService) Run(ctx context.Context) {
	ticker := time.NewTicker(noticesBackground)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if auto, _ := n.Settings.AutoCheckUpdates(); auto {
				n.Refresh()
			}
		}
	}
}

func (n *NoticeService) Fetch(ctx context.Context) {
	fetched, err := n.Client().FetchNotices(ctx)
	now := n.Now()
	n.Mu.Lock()
	n.FetchedAt, n.Failed = now, err != nil
	if err == nil {
		n.Notices = fetched.Notices.Notices
	}
	n.Mu.Unlock()
	if err != nil {
		n.Log.Debug("notices not fetched", "err", err)
		return
	}
	keep := []string{}
	for _, x := range fetched.Notices.Notices {
		keep = append(keep, x.ID)
	}
	if err := n.Store.DeleteNoticeReadsExcept(keep); err != nil {
		n.Log.Debug("Notices: prune read marks", "err", err)
	}
	n.LogSecurity()
}

// LogSecurity writes each security notice that applies here to the server
// log once, so log alerting catches it where nobody reads the console.
func (n *NoticeService) LogSecurity() {
	facts := n.facts()
	n.Mu.Lock()
	defer n.Mu.Unlock()
	if n.Logged == nil {
		n.Logged = map[string]bool{}
	}
	for _, x := range n.Notices {
		if x.Kind != distribution.KindSecurity || n.Logged[x.ID] || !x.Applies(facts) {
			continue
		}
		n.Logged[x.ID] = true
		n.Log.Warn("security notice from the publisher applies to this installation",
			"notice", x.ID, "severity", x.Severity, "title", x.Title["en"], "url", x.URL)
	}
}

func (n *NoticeService) facts() distribution.NoticeFacts {
	channel, _ := n.Settings.UpdateChannel()
	return distribution.NoticeFacts{Channel: channel, BuiltAt: version.BuildDate, Vendors: n.fleetVendors(), Now: n.Now()}
}

// fleetVendors are the accelerator vendors of the fleet's nodes, read at
// most once per noticeVendorsTTL.
func (n *NoticeService) fleetVendors() []string {
	n.Mu.Lock()
	if !n.VendorsAt.IsZero() && n.Now().Sub(n.VendorsAt) < noticeVendorsTTL {
		vendors := n.Vendors
		n.Mu.Unlock()
		return vendors
	}
	n.Mu.Unlock()
	vendors, err := n.Store.FleetVendors()
	if err != nil {
		n.Log.Debug("Notices: read the fleet's vendors", "err", err)
		return nil
	}
	n.Mu.Lock()
	n.Vendors, n.VendorsAt = vendors, n.Now()
	n.Mu.Unlock()
	return vendors
}

// severityRank orders the bell: most urgent first.
var severityRank = map[string]int{distribution.SeverityCritical: 0, distribution.SeverityImportant: 1, distribution.SeverityInfo: 2}

func (n *NoticeService) List(userID uint) (dto.NoticeList, error) {
	reads, err := n.Store.NoticeReads(userID)
	if err != nil {
		return dto.NoticeList{}, err
	}
	facts := n.facts()
	n.Mu.Lock()
	notices := append([]distribution.Notice(nil), n.Notices...)
	n.Mu.Unlock()
	out := dto.NoticeList{Notices: []dto.Notice{}}
	for _, x := range notices {
		if !x.Applies(facts) {
			continue
		}
		published := x.StartsAt
		if published.IsZero() {
			published = n.Started
		}
		out.Notices = append(out.Notices, dto.Notice{ID: x.ID, Severity: x.Severity, Kind: x.Kind, Title: x.Title, Body: x.Body,
			URL: x.URL, PublishedAt: published.UTC(), Read: reads[x.ID]})
	}
	sort.SliceStable(out.Notices, func(i, j int) bool {
		a, b := out.Notices[i], out.Notices[j]
		if severityRank[a.Severity] != severityRank[b.Severity] {
			return severityRank[a.Severity] < severityRank[b.Severity]
		}
		return a.PublishedAt.After(b.PublishedAt)
	})
	for _, x := range out.Notices {
		if !x.Read {
			out.Unread++
		}
	}
	return out, nil
}

func (n *NoticeService) MarkRead(userID uint, ids []string) error {
	return n.Store.MarkNoticesRead(userID, ids, n.Now())
}
