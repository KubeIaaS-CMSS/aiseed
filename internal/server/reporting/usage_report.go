package reporting

import (
	"context"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/api"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/distribution"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/usagereport"
	"aiseed.ai/aiseed/internal/server/uxstore"
	"aiseed.ai/aiseed/internal/version"
)

// UsageReporter is the user experience improvement program: once a day it
// sends one report of the previous UTC day (docs/reference/usage-report.md)
// to the publisher, and the console can preview it and switch it off.
type UsageReporter struct {
	Store    *store.Store
	UX       *uxstore.Store // nil: no gateway traffic is counted
	Settings Settings
	Sender   *usagereport.Sender
	Log      *slog.Logger
	Now      func() time.Time
	Counts   usagereport.Counters
	// onlineNodes is the current authenticated control-session count. Nil
	// keeps the stored-state fallback of an offline report fixture.
	OnlineNodes func() int

	// kick wakes the scheduler when the program is switched on, so the first
	// report goes out at once instead of at the next idle check.
	Kick chan struct{}

	Mu   sync.Mutex
	Last *dto.UsageReportAttempt
	// failedDay is a day whose report no endpoint took; it is not tried
	// again, the next day's report carries its in-process counts instead.
	FailedDay string
}

var _ api.UsageReport = (*UsageReporter)(nil)

// New builds the daily usage report and the notice bell.
// Both reach out through channel's Client: the report to its endpoints, the
// notices to the distribution sources.
func New(st *store.Store, ux *uxstore.Store, settings Settings, channel *distribution.Client, log *slog.Logger, onlineNodes func() int) (*UsageReporter, *NoticeService) {
	usage := &UsageReporter{Store: st, UX: ux, Settings: settings, Log: log, Now: time.Now,
		Sender: &usagereport.Sender{HTTP: channel.HTTP}, Kick: make(chan struct{}, 1), OnlineNodes: onlineNodes}
	notices := &NoticeService{Store: st, Client: func() *distribution.Client { return channel }, Settings: settings,
		Log: log, Now: time.Now, Started: time.Now().UTC()}
	return usage, notices
}

// IdleInterval is how often the scheduler looks again while nothing is due, so
// switching the program on or off, or a clock change, is noticed in time.
const IdleInterval = time.Hour

// usageDeliverTimeout bounds one delivery, every endpoint included.
const usageDeliverTimeout = 30 * time.Second

func (u *UsageReporter) Counters() *usagereport.Counters { return &u.Counts }

func (u *UsageReporter) enabled() bool {
	on, _ := u.Settings.UsageReport()
	return on
}

func (u *UsageReporter) Status() dto.UsageReportStatus {
	on, editable := u.Settings.UsageReport()
	out := dto.UsageReportStatus{Enabled: on, Editable: editable}
	out.LastDay, _ = u.Store.UsageReportLastDay()
	u.Mu.Lock()
	if u.Last != nil {
		last := *u.Last
		out.LastAttempt = &last
	}
	failed := u.FailedDay
	u.Mu.Unlock()
	if on && out.LastDay != "" {
		_, due := usagereport.Next(u.Settings.InstallID(), laterDay(out.LastDay, failed), u.Now())
		out.NextDueAt = &due
	}
	return out
}

// SetEnabled saves the switch. Switching the program on forgets the last
// day reported, so a report goes out at once, as on a first start.
func (u *UsageReporter) SetEnabled(on bool) error {
	was := u.enabled()
	if err := u.Settings.SetUsageReport(on); err != nil {
		return err
	}
	if on && !was {
		if err := u.Store.SetUsageReportLastDay(""); err != nil {
			return err
		}
		u.Mu.Lock()
		u.FailedDay = ""
		u.Mu.Unlock()
		select {
		case u.Kick <- struct{}{}:
		default:
		}
	}
	return nil
}

// Preview builds the report that is due next from what is known now,
// without taking the in-process counts it shows.
func (u *UsageReporter) Preview(ctx context.Context) ([]byte, error) {
	last, err := u.Store.UsageReportLastDay()
	if err != nil {
		return nil, err
	}
	now := u.Now()
	day, _ := usagereport.Next(u.Settings.InstallID(), last, now)
	report, err := u.Build(ctx, day, now, u.Counts.Peek())
	if err != nil {
		return nil, err
	}
	return usagereport.Encode(report)
}

// Run sends each day's report when it is due until ctx ends.
func (u *UsageReporter) Run(ctx context.Context) {
	for {
		wait := u.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		case <-u.Kick:
		}
	}
}

// tick sends the report if one is due and says how long to wait before
// looking again.
func (u *UsageReporter) Tick(ctx context.Context) time.Duration {
	if !u.enabled() {
		// What happened while the program was off is never reported.
		u.Counts.Drain()
		return IdleInterval
	}
	installID := u.Settings.InstallID()
	if installID == "" {
		return IdleInterval
	}
	last, err := u.Store.UsageReportLastDay()
	if err != nil {
		u.Log.Debug("usage report: read the last day", "err", err)
		return IdleInterval
	}
	now := u.Now()
	u.Mu.Lock()
	failed := u.FailedDay
	u.Mu.Unlock()
	day, due := usagereport.Next(installID, laterDay(last, failed), now)
	// A first start, or the program switched back on, reports at once (the
	// day before); after that, one report a day when it is due.
	if last != "" && now.Before(due) {
		return min(due.Sub(now), IdleInterval)
	}
	u.send(ctx, day, now)
	return time.Minute
}

func (u *UsageReporter) send(ctx context.Context, day, now time.Time) {
	name := day.Format(usagereport.DayLayout)
	drained := u.Counts.Drain()
	report, err := u.Build(ctx, day, now, drained)
	if err == nil {
		deliverCtx, cancel := context.WithTimeout(ctx, usageDeliverTimeout)
		_, _, err = u.Sender.Send(deliverCtx, report)
		cancel()
	}
	attempt := &dto.UsageReportAttempt{At: now.UTC(), Day: name, OK: err == nil}
	if err != nil {
		attempt.Error = err.Error()
		u.Counts.Restore(drained)
		u.Log.Debug("usage report not delivered", "day", name, "err", err)
	} else if err := u.Store.SetUsageReportLastDay(name); err != nil {
		u.Log.Debug("usage report: record the day", "day", name, "err", err)
	}
	u.Mu.Lock()
	u.Last = attempt
	if !attempt.OK {
		u.FailedDay = name
	}
	u.Mu.Unlock()
}

// laterDay is the later of two days in DayLayout ("" is earliest).
func laterDay(a, b string) string {
	if b > a {
		return b
	}
	return a
}

// build assembles the report of day from the database, the gateway's request
// counts and the in-process counts.
func (u *UsageReporter) Build(ctx context.Context, day, now time.Time, counts map[string][]usagereport.Count) (*usagereport.Report, error) {
	since, until := usagereport.Window(day)
	facts, err := u.Store.UsageFacts(since, until, now)
	if err != nil {
		return nil, err
	}
	channel, _ := u.Settings.UpdateChannel()
	r := &usagereport.Report{
		Schema: usagereport.Schema, InstallID: u.Settings.InstallID(), Day: day.Format(usagereport.DayLayout),
		Server: usagereport.Server{Version: version.Version, Channel: channel, Edition: version.Edition, OS: runtime.GOOS, Arch: runtime.GOARCH,
			SchemaVersion: facts.SchemaVersion},
	}
	environmentOf(&r.Environment, facts)
	if u.OnlineNodes != nil {
		r.Environment.OnlineNodes = u.OnlineNodes()
	}
	usageOf(&r.Usage, facts)
	tasksOf(&r.Tasks, facts, since, until)
	r.Errors = usagereport.Errors{
		Events: namedCounts(facts.Events), ImagesFailed: facts.ImagesFailed, ModelFilesFailed: facts.ModelFilesFailed,
		APIErrors: counts[usagereport.KindAPIError], Panics: counts[usagereport.KindPanic], Protocol: counts[usagereport.KindProtocol],
	}
	r.Usage.Routes = counts[usagereport.KindRoute]
	r.Usage.Logins = counts[usagereport.KindLogin]
	if u.UX != nil {
		byDeployment, err := u.UX.RequestsByDeployment(ctx, since.UnixMilli(), until.UnixMilli()-1)
		if err != nil {
			return nil, err
		}
		engines := map[uint]string{}
		for _, d := range facts.Deployments {
			engines[d.ID] = d.Engine
		}
		var gateway []usagereport.Count
		for id, n := range byDeployment {
			gateway = append(gateway, usagereport.Count{Name: orUnknown(engines[id]), N: int(n)})
		}
		r.Usage.GatewayRequests = gateway
	}
	return r, nil
}

func environmentOf(e *usagereport.Environment, f store.UsageFacts) {
	add := func(c *usagereport.Counts, name string) {
		*c = append(*c, usagereport.Count{Name: orUnknown(name), N: 1})
	}
	for _, n := range f.Nodes {
		e.Nodes++
		if n.State == store.NodeStateOnline {
			e.OnlineNodes++
		}
		add(&e.AgentVersions, n.AgentVersion)
		add(&e.OS, n.OS)
		add(&e.Kernels, usagereport.MajorMinor(n.Kernel))
		add(&e.Arch, n.Arch)
		if n.GPUVendor != "" {
			add(&e.Vendors, n.GPUVendor)
			add(&e.Drivers, joinNonEmpty(n.GPUVendor, usagereport.Major(n.GPUDriver)))
		}
		if n.Framework != "" {
			add(&e.Frameworks, joinNonEmpty(n.Framework, usagereport.MajorMinor(n.FrameworkVersion)))
		}
		add(&e.Runtimes, n.RuntimeDriver)
		mode := n.ConnectMode
		if mode == "" {
			mode = "agent_dial"
		}
		add(&e.ConnectModes, mode)
		switch {
		case n.Cloud:
			add(&e.Onboarding, "cloud")
		case n.SSH:
			add(&e.Onboarding, "ssh")
		default:
			add(&e.Onboarding, "agent")
		}
	}
	for _, c := range f.Cards {
		switch {
		case c.Ownership != "":
			e.CardOwnership = append(e.CardOwnership, usagereport.Count{Name: c.Ownership, N: c.Count})
		default:
			e.GPUModels = append(e.GPUModels, usagereport.Count{Name: orUnknown(c.Name), N: c.Count})
		}
		if c.HealthCode != "" {
			e.CardHealth = append(e.CardHealth, usagereport.Count{Name: c.HealthCode, N: c.Count})
		}
	}
	e.Providers = namedCounts(f.Providers)
	e.Storages = namedCounts(f.Storages)
}

// modelHubs are the model sources whose repository IDs are public names, and
// the host a credential for each is kept under.
var modelHubs = map[string]string{"huggingface": "huggingface.co", "modelscope": "modelscope.cn"}

func usageOf(u *usagereport.Usage, f store.UsageFacts) {
	tokens := map[string]bool{}
	for _, host := range f.TokenHosts {
		tokens[host] = true
	}
	add := func(c *usagereport.Counts, name string) {
		*c = append(*c, usagereport.Count{Name: orUnknown(name), N: 1})
	}
	for _, d := range f.Deployments {
		u.Deployments++
		add(&u.DeploymentEngines, d.Engine)
		add(&u.DeploymentStates, d.State)
		if d.NNodes > 1 {
			u.MultiNode++
		}
		if d.Sleepable {
			u.Sleepable++
		}
		if d.PartitionBackend != "" {
			add(&u.DGPU, d.PartitionBackend)
		}
		source := d.TemplateSource
		if source == "" {
			source = "none"
		}
		add(&u.TemplateSources, source)
		if d.TemplateSource == "upstream" && d.TemplateModel != "" {
			add(&u.Templates, d.TemplateModel)
		}
		add(&u.Models, publicModelName(d, tokens))
	}
	u.PD = f.PDDeployments
	u.InstanceStates = namedCounts(f.InstanceStates)
}

// publicModelName names a deployment's model when its repository is
// certainly public: a built-in template's, or one from a hub the platform
// holds no credential for (every download from it was anonymous, so the
// repository is public). Anything else is "custom".
func publicModelName(d store.UsageDeployment, tokens map[string]bool) string {
	host, hub := modelHubs[d.ModelSource]
	if !hub || d.ModelSourceID == "" {
		return "custom"
	}
	if d.TemplateSource == "upstream" || !tokens[host] {
		return d.ModelSource + ":" + d.ModelSourceID
	}
	return "custom"
}

func tasksOf(t *usagereport.Tasks, f store.UsageFacts, since, until time.Time) {
	for _, d := range f.Deployments {
		if !d.CreatedAt.Before(since) && d.CreatedAt.Before(until) {
			t.DeploymentsCreated = append(t.DeploymentsCreated, usagereport.Count{Name: orUnknown(d.Engine), N: 1})
		}
	}
	type life struct {
		created       time.Time
		ready, failed bool
	}
	started := map[string]*life{}
	for _, e := range f.Lifecycle {
		if e.Created {
			if !e.At.Before(since) && e.At.Before(until) {
				started[e.InstanceUUID] = &life{created: e.At}
			}
			continue
		}
		l := started[e.InstanceUUID]
		if l == nil || l.ready || l.failed {
			continue
		}
		switch e.State {
		case proto.InstRunning:
			l.ready = true
			t.ReadySeconds = append(t.ReadySeconds, usagereport.Count{Name: usagereport.DurationBucket(e.At.Sub(l.created)), N: 1})
		case proto.InstFailed:
			l.failed = true
		}
	}
	for _, l := range started {
		t.InstancesStarted++
		if l.ready {
			t.InstancesReady++
		}
		if l.failed {
			t.InstancesFailed++
		}
	}
	for _, m := range f.ModelFiles {
		t.ModelFiles = append(t.ModelFiles, usagereport.Count{Name: joinNonEmpty(orUnknown(m.Acquisition), orUnknown(m.State)), N: 1})
		if m.Acquisition == "download" {
			t.ModelBytes = append(t.ModelBytes, usagereport.Count{Name: usagereport.SizeBucket(m.SizeBytes), N: 1})
		}
	}
	for _, b := range f.Benchmarks {
		dataset := b.DatasetKind
		if dataset == "" {
			dataset = "random"
		}
		t.Benchmarks = append(t.Benchmarks, usagereport.Count{Name: strings.Join([]string{orUnknown(b.Mode), dataset, orUnknown(b.State)}, " "), N: 1})
	}
}

func namedCounts(in []store.NameCount) usagereport.Counts {
	out := make(usagereport.Counts, 0, len(in))
	for _, c := range in {
		out = append(out, usagereport.Count{Name: orUnknown(c.Name), N: c.Count})
	}
	return out
}

func orUnknown(s string) string {
	if strings.TrimSpace(s) == "" {
		return usagereport.Unknown
	}
	return s
}

func joinNonEmpty(parts ...string) string {
	var kept []string
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, " ")
}
