// Package app is the server assembly root: it wires config, store, bus, hub and
// the HTTP surface, and owns startup/graceful-shutdown.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/obsingest"
	"aiseed.ai/aiseed/internal/server/offlinepkg"
	"aiseed.ai/aiseed/internal/server/planning"
	"aiseed.ai/aiseed/internal/server/proxy/storeplane"
	"aiseed.ai/aiseed/internal/version"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/selflog"
	"aiseed.ai/aiseed/internal/server/accesslog"
	"aiseed.ai/aiseed/internal/server/agentbin"
	"aiseed.ai/aiseed/internal/server/agentupgrade"
	"aiseed.ai/aiseed/internal/server/api"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/batch"
	"aiseed.ai/aiseed/internal/server/benchexec"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/controller"
	"aiseed.ai/aiseed/internal/server/deploy"
	"aiseed.ai/aiseed/internal/server/deployment"
	"aiseed.ai/aiseed/internal/server/expose"
	"aiseed.ai/aiseed/internal/server/healthcheck"
	"aiseed.ai/aiseed/internal/server/hub"
	"aiseed.ai/aiseed/internal/server/inferencecatalog/packages"
	"aiseed.ai/aiseed/internal/server/logsvl"
	"aiseed.ai/aiseed/internal/server/modelmeta"
	"aiseed.ai/aiseed/internal/server/network"
	"aiseed.ai/aiseed/internal/server/outbound"
	"aiseed.ai/aiseed/internal/server/provider"
	_ "aiseed.ai/aiseed/internal/server/provider/all" // register drivers
	"aiseed.ai/aiseed/internal/server/provision"
	"aiseed.ai/aiseed/internal/server/proxy"
	"aiseed.ai/aiseed/internal/server/recovery"
	"aiseed.ai/aiseed/internal/server/slurmsweep"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/tsdbvm"
	"aiseed.ai/aiseed/internal/server/webterm"
	"aiseed.ai/aiseed/internal/server/webui"
)

// App holds the assembled server.
type App struct {
	cfg           Config
	routes        http.Handler // the API router (RouteInventory)
	log           *slog.Logger
	store         *store.Store
	bus           *bus.Bus
	hub           *hub.Hub
	ctrl          *controller.Controller
	agentUpgrades *agentupgrade.Service
	obs           *observability
	ops           *opsStats // usage analytics' long-term statistics
	recovery      *recovery.Recoverer
	// proxyAcct is proxy request accounting (see accounting.go in the proxy
	// package).
	proxyAcct      *proxy.Accountant
	proxy          *proxy.Proxy
	health         *healthcheck.Checker   // the deployments' health checks
	cards          *cardHealth            // each card's checks and their failure records
	batches        *batch.Service         // the Batch API's executor and files
	telemetry      *telemetryService      // the request trace export
	metricsForward *metricsForwardService // the metrics storage setting (ADR 0085)
	logsStorage    *logsStorageService    // the log storage setting (ADR 0086)
	// metricsVM is the one metrics store: VictoriaMetrics (ADR 0085), the
	// store every monitor read and every ingested sample goes through.
	metricsVM *tsdbvm.Store
	// logsVL is the one log store: VictoriaLogs (ADR 0086), with a disk
	// spool so an unreachable endpoint does not lose log lines.
	logsVL *logsvl.Reader
	// victoria owns the local VM/VL child processes when the server started
	// them (ADR 0087). Nil when both stores run on external endpoints.
	victoria *victoriaManager
	http     *http.Server
	// ln is created by Run instead of http.Server.ListenAndServe so tests can
	// bind an ephemeral port and discover the actual address through Addr.
	// trackingListener also lets shutdown close hijacked agent websocket
	// connections, which net/http otherwise leaves alive.
	lnMu sync.RWMutex
	lns  []*trackingListener
	// settings serves server.yaml to the API; restart cancels Run so the
	// service manager starts the process again.
	settings *serverSettings
	// lifetime separates the assembled resources from one cancellable Run.
	lifetime appLifetime
	// selfLog captures the server's own error-level slog records into the
	// logstore under source=server; nil disables the drain loop.
	selfLog *selflog.Collector
	// usage is the user experience improvement program's daily report;
	// notices the console's notice bell.
	usage   *usageReporter
	notices *noticeService
	// scaleReplicas sets a deployment's replica count as the API does
	// (planning.Scaling, which the handlers share), for the scheduling
	// automation's replica schedules.
	scaleReplicas func(deploymentID uint, role string, replicas int) error
	// ext is what the extension modules registered (extension_start.go).
	ext *extensionSet
	// slurmSweep removes the Slurm nodes that left their cluster, asking the
	// cloud about the nodes of entries made from a cloud cluster.
	slurmSweep *slurmsweep.Sweeper
	benchmarks *benchexec.Executor
}

// New builds the server from config.
func New(cfg Config, log *slog.Logger) (*App, error) {
	cfg = normalizeRuntimeConfig(cfg)
	if _, err := cfg.proxyEntries(); err != nil {
		return nil, err
	}
	// Reject an old installation before changing its files or unpacking agents.
	if cfg.DBPath == "" {
		cfg.DBPath = filepath.Join(cfg.DataDir, "aiseed.db")
	}
	if err := store.ValidateTenantDatabase(cfg.DBPath); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return nil, err
	}
	// Validate release artifacts before opening stores: a failed upgrade must
	// leave even ancillary databases readable by the previous server.
	agents, err := agentbin.PrepareForServer(cfg.DataDir, log)
	if err != nil {
		return nil, fmt.Errorf("prepare embedded agents: %w", err)
	}
	cfg.agents = agents
	b := bus.New()
	st, master, err := openServeStore(cfg, b, log)
	if err != nil {
		return nil, err
	}
	return assembleBusiness(cfg, log, b, st, master)
}

// assembleBusiness builds the business server on an open store. It owns st
// from the call on: a failure closes it.
func assembleBusiness(cfg Config, log *slog.Logger, b *bus.Bus, st *store.Store, master string) (a *App, err error) {
	a = &App{cfg: cfg, log: log, store: st, bus: b, selfLog: cfg.SelfLog}
	defer func(built *App) {
		if err != nil {
			_ = built.Close()
		}
	}(a)
	// The node lists, the dashboard and the monitor share one snapshot of the
	// fleet instead of each reading every node and card per request.
	st.EnableFleetNodeSnapshot(nil)
	catalogPackages, err := packages.New(filepath.Join(cfg.DataDir, "catalog-packages"))
	if err != nil {
		return nil, err
	}
	// A single server owns its store, so every start applies the startup state.
	if err := applyStartupState(cfg, st, catalogPackages, log); err != nil {
		return nil, err
	}
	// One network service for every component, so they all resolve against
	// the same catalog: every network declared in the store.
	networks := network.New(st, network.StoreCatalog{Store: st})
	readPrivateHosts := privateHostPermissions(cfg, log)
	h, err := newPolicyHub(st, log, cfg.PeerRelay, networks, readPrivateHosts)
	if err != nil {
		return nil, err
	}
	// Besides the listed proxies, the public entry point's connector on this
	// host while `aiseed expose` has it enabled (ADR 0049).
	proxies, invalidProxies := auth.NewProxyTrust(cfg.TrustedProxies, expose.NewStore(cfg.DataDir).WatchEnabled().Enabled)
	for _, raw := range invalidProxies {
		log.Warn("invalid trusted proxy, ignored", "value", raw)
	}
	h.SetProxyTrust(proxies)
	modelLogoDir := filepath.Join(cfg.DataDir, "model-logos")
	if err := os.MkdirAll(modelLogoDir, 0o755); err != nil {
		return nil, err
	}
	pruneCatalogPackages(st, catalogPackages, log)
	h.SetRuntimeAssetLoader(func(packageDigest, modelID, file string) ([]byte, error) {
		return catalogPackages.ReadAsset(strings.ToLower(strings.TrimSpace(packageDigest)), modelID, file)
	})
	deploy.SetDefaultImage(deploy.EngineVLLM, cfg.VLLMImage)
	ctrl := controller.New(st, h, log)
	ctrl.SetNetworks(networks)
	h.SetEnginePorts(ctrl.EnginePorts)
	px := proxy.New(storeplane.New(st), networks, storeplane.Tunnels(h), log, cfg.ProxyMaxBodyBytes)
	a.proxy = px
	ctrl.SetDrainProbe(px)

	// Credential encryption for cloud providers (master secret persisted in data dir).
	box, err := auth.NewSecretbox(master)
	if err != nil {
		return nil, err
	}
	st.SetSecretbox(box)
	// The network settings' proxies become proxy entries once the key that
	// seals their passwords is there; until that succeeds they stay put.
	if err := st.CarryOverNetworkProxies(); err != nil {
		log.Warn("carry the network settings' proxies over to the pull settings", "err", err)
	}
	ensurePlatformSSHKey(st, log)
	warnUnmanagedStoragePaths(st, cfg.StorageProbeRoots, log)
	jwtSigner, err := auth.NewTokenSigner(master, 24*time.Hour)
	if err != nil {
		return nil, err
	}
	provSvc := provider.NewService(st, box)
	if err := provider.UseDataDir(cfg.DataDir); err != nil {
		log.Warn("cloud provider state stays in memory", "err", err)
	}

	ctrl.SetInferenceNodeLifecycleHandler(provSvc)
	// The one metrics store (ADR 0085): VictoriaMetrics, injected into the
	// ingest pipeline so obsingest writes it and every monitor read answers
	// from it — there is no local metrics.db and no read-source switch.
	vms := tsdbvm.New(tsdbvm.Options{
		ReadPrivateHosts: readPrivateHosts,
		SpoolDir:         filepath.Join(cfg.DataDir, "metric-spool"),
	})
	a.metricsVM = vms
	// Start local VM/VL child processes when no external endpoint is
	// configured (ADR 0087). This must happen before resolveMetricsEndpoint
	// / resolveLogsEndpoint return, so the endpoints they hand to tsdbvm
	// and logsvl point at the local children.
	mgr, err := startVictoriaProcesses(context.Background(), cfg, st, log)
	if err != nil {
		return nil, err
	}
	a.victoria = mgr
	// When local processes were started, the manager holds their endpoints;
	// resolve them now so tsdbvm/logsvl write to the right address. When
	// they were not (stored/config mode), the resolver returns the external
	// URL directly.
	var endpoint string
	var headers map[string]string
	if mgr != nil && mgr.metricsEndpoint() != "" {
		endpoint, headers = mgr.metricsEndpoint(), nil
	} else {
		endpoint, headers, err = resolveMetricsEndpoint(&cfg, st)
		if err != nil {
			return nil, err
		}
	}
	if err := vms.Configure(endpoint, headers); err != nil {
		return nil, err
	}
	// The one log store (ADR 0086): VictoriaLogs, injected into the ingest
	// pipeline so obsingest writes it and every log read answers from it —
	// there is no logs.db, no shadow and no combined store. The disk spool
	// keeps lines that VL could not accept until it answers again.
	vlReader := logsvl.NewWithSpool(logsvl.Options{
		Timeout:          10 * time.Second,
		ReadPrivateHosts: readPrivateHosts,
	}, filepath.Join(cfg.DataDir, "log-spool"), 0)
	a.logsVL = vlReader
	var vlEndpoint string
	var vlHeaders map[string]string
	if mgr != nil && mgr.logsEndpoint() != "" {
		vlEndpoint, vlHeaders = mgr.logsEndpoint(), nil
	} else {
		vlEndpoint, vlHeaders, err = resolveLogsEndpoint(&cfg, st)
		if err != nil {
			return nil, err
		}
	}
	if err := vlReader.Configure(vlEndpoint, vlHeaders); err != nil {
		vlReader.Close()
		return nil, err
	}
	// Metrics + logs stores, wired to the hub ingest sinks.
	obs, err := openObservability(cfg.DataDir, vms, vlReader)
	if err != nil {
		vlReader.Close()
		return nil, err
	}
	a.obs = obs
	diag := newDiagnostics(cfg, st, h, obs, px, log)
	obs.SetDeploymentResolver(obsingest.WrapDeploymentLookup(func(instanceUUID string) (uint, error) {
		inst, err := st.InstanceByUUID(instanceUUID)
		if err != nil {
			return 0, err
		}
		return inst.DeploymentID, nil
	}, store.ErrNotFound))
	h.SetSinks(func(instanceUUID string, samples []proto.MetricSample) {
		obs.IngestMetrics(instanceUUID, samples)
		px.ObserveEngineMetrics(samples)
	}, obs.IngestLogs)
	h.SetLogIngestWait(obs.IngestLogsWait)
	h.SetBenchmarkDetailSink(newAgentBenchmarkDetailSink(filepath.Join(cfg.DataDir, "benchmark-artifacts"), st).Handle)

	// Proxy request accounting (plan-9-18-monitor-center.md §4.3): counts
	// completed /v1 requests per deployment+class and flushes to tsdb every
	// 10s through the same ingest path agent-reported metrics use.
	acct := proxy.NewAccountant(proxyMetricsSink(obs), log)
	px.SetAccountant(acct)
	if err := a.openRequestSinks(readPrivateHosts); err != nil {
		return nil, err
	}
	ops, telemetry := a.ops, a.telemetry
	metricsForward, logsStorage := a.metricsForward, a.logsStorage

	ai := newAIService(st, obs, box, h.Online)
	ai.setProxy(px)
	ai.log = log
	ai.readPrivateHosts = readPrivateHosts
	health := healthcheck.New(healthSource{store: st}, healthSender{proxy: px})
	// The deployment and instance lists, the dashboard, the monitor and the
	// batches' model list share one snapshot of every deployment and instance.
	lists := deployment.NewListsWithConnections(st, modelPreparation{h, ctrl}, nil, h.Online)
	batches := batch.New(batchRepo{st}, batchSender{px}, batch.Config{Dir: filepath.Join(cfg.DataDir, "batch-files"), Models: batchModels{st, modelPreparation{h, ctrl}, lists}, PriorityClasses: priorityClassExists(st), Log: log})
	monSvc := newMonitorAPIServiceOn(lists, st, obs.TSDB(), nil, newRequestSource(st, px.LiveRequests, obs.UX()), health.Health, modelPreparation{h, ctrl}, h.Online)

	a.hub, a.ctrl, a.proxyAcct, a.health, a.batches = h, ctrl, acct, health, batches
	a.slurmSweep = newSlurmSweep(log, st, provSvc, h.Kick)
	var restart func()
	if cfg.SelfRestart {
		restart = a.requestRestart
	}
	a.settings = newServerSettings(cfg, restart, st.SnapshotTo)
	a.settings.readPrivateHosts = readPrivateHosts
	a.settings.installID = installIDOf(master)
	outside := outsideSources(st, readPrivateHosts, cfg.Distribution)
	a.usage, a.notices = newImprovementProgram(st, obs.UX(), a.settings, outside.Channel, log, h.SessionCount)
	h.SetUsageCounters(a.usage.Counters())
	if a.cards, err = newCardHealth(log, st, h); err != nil {
		return nil, err
	}

	dlDir := filepath.Join(cfg.DataDir, "dl")
	_ = os.MkdirAll(dlDir, 0o755)
	readAgent := func(name string) ([]byte, error) { return cfg.agents.Read(dlDir, name) }
	provSvc.SetAgentBinaryReader(readAgent)
	h.SetAgentBinaryReader(readAgent)
	a.agentUpgrades, err = newAgentUpgrades(st, h, px, cfg.DataDir, cfg.agents, log)
	if err != nil {
		return nil, err
	}

	sshHostKeys, err := provision.NewFileHostKeyStore(filepath.Join(cfg.DataDir, "ssh-hostkeys.json"))
	if err != nil {
		return nil, err
	}
	nodePrechecker := provision.NewSSHPrechecker()
	nodePrechecker.HostKeys = sshHostKeys
	nodeInstaller := provision.NewSSHInstaller(readAgent)
	nodeInstaller.HostKeys = sshHostKeys
	nodeInstaller.UdockerBundleSource = cfg.UdockerBundleSource
	provision.SetSSHProxy(cfg.SSHProxy)
	provSvc.ConfigureDrivers(nodeInstaller)
	recoveryCtx, recoveryCancel := context.WithTimeout(context.Background(), 15*time.Second)
	if err := provSvc.RecoverStartup(recoveryCtx); err != nil {
		log.Warn("provider startup recovery incomplete", "err", err)
	}
	recoveryCancel()
	recoverer := recovery.New(st, h, provSvc, nodeInstaller, log, recovery.Config{
		Enabled: cfg.RecoveryEnabled, GracePeriod: cfg.RecoveryGracePeriod,
		InitialInterval: cfg.RecoveryInitialInterval, BackoffMultiplier: cfg.RecoveryBackoffMultiplier,
		MaxInterval: cfg.RecoveryMaxInterval, RestartWait: cfg.RecoveryRestartWait,
	})
	a.recovery = recoverer

	metadataClient := &http.Client{Transport: outbound.TransportWithPrivateHosts(func() (proto.NetworkConfig, error) { return planning.ControlPlaneNetwork(st) }, readPrivateHosts)}
	a.benchmarks = benchexec.New(benchexec.Deps{
		Store: st, Bus: b, NodeSync: h, Secretbox: box,
		ArtifactDir:   filepath.Join(cfg.DataDir, "benchmark-artifacts"),
		MetricsIngest: obs.IngestMetrics,
		Transport:     func() http.RoundTripper { return metadataClient.Transport },
		LoopbackURL:   a.settings.LoopbackURL, GatewayCredential: api.GatewayCredentialCheck(st, jwtSigner), Log: log,
	})
	apiDeps := api.Deps{
		NodeDoctor: newNodeDoctor(st, h, nodeInstaller),

		Store: st,
		Bus:   b,
		Log:   log,
		GatewayStatus: api.GatewayStatus{
			SessionCount: h.SessionCount,
			RoutingReady: px.RoutingReady,
			Metrics:      gatewayMetrics(px, obs.UX(), a.metricsForward, a.metricsVM),
		},
		AgentConnect:   h.ServeWS,
		InstallSh:      a.installHandler(),
		RecentRejects:  func() []dto.AgentReject { return agentRejectDTOs(h.RecentRejects()) },
		AgentUpgrades:  api.AgentUpgradeHooks{Service: agentUpgradeAPI{service: a.agentUpgrades}, Errors: h.UpgradeErrors},
		UIHandler:      withDL(cfg.agents.Handler(dlDir), offlinepkg.NewServer(filepath.Join(cfg.DataDir, "offline"), version.String(), readAgent), webui.HandlerFS(cfg.Extensions.ui()), a.agentUpgrades.DownloadBinary),
		Online:         h.Online,
		Orders:         ctrl.Orders(),
		KickNode:       h.Kick,
		NodeSync:       h,
		CallNode:       h.CallNode,
		ModelTransfers: ctrl.Transfers(),
		PeerSync: api.PeerSyncHooks{
			SyncImageWithRate: h.SyncImageFromRate,
			ProbeImage:        h.ProbeImagePath,
			ProbeImageResult:  h.ProbeImagePathResult,
			RetryImage:        h.RetryImageSync,
		},
		Preparation: modelPreparation{h, ctrl},
		Lists:       lists,
		NodeRuntime: h,
		Outside:     outside,
		ImageFetch: api.ImageFetchHooks{
			Pull:   h.PullImage,
			Cancel: h.CancelImageTransfer,
			Remove: h.RemoveImageFromNode,
		},
		InspectImage:             h.InspectImage,
		ImageExists:              h.ImageExists,
		CatalogPackages:          catalogPackages,
		ModelLogoDir:             modelLogoDir,
		ForgetInitialCredentials: forgetInitialCredentials(cfg),
		FetchModelMeta: func(ctx context.Context, source, repo, revision, subfolder string, candidates []string) (*modelmeta.Meta, error) {
			return modelmeta.FetchFrom(ctx, source, repo, revision, subfolder, candidates, metadataClient, planning.ModelLogins(st))
		},
		ServerDialAgent:    h.DialAgentWithSecret,
		NodeStreams:        peerTransferStreams{h},
		OpenTerminal:       h.OpenTerminal,
		NodeCaps:           h.NodeCaps,
		Terminal:           webterm.New(st),
		WakeHeld:           wakeHeldBy(px),
		ProxyV1:            dataPlane(px.ModelsHandler(), px.KeyHandler(), batches.V1Handler(batchAuth(px)), px.Handler()),
		Batches:            batchConsole{batches},
		PlaygroundV1:       px.PlaygroundHandler(box),
		NodePrecheck:       nodePrechecker,
		NodeInstaller:      connectionInstaller(nodeInstaller, cfg.DataDir),
		Providers:          provSvc,
		Networks:           networks,
		Server:             a.settings,
		MetricsQuery:       obs.queryMetrics,
		MetricsLatest:      obs.latestMetrics,
		MetricsIngest:      obs.IngestMetrics,
		LogsSearch:         obs.searchLogs,
		LogsContext:        obs.contextLogs,
		LogsHistogram:      obs.histogramLogs,
		LogsGroups:         obs.groupsLogs,
		Monitor:            monitorService{Service: monSvc},
		Telemetry:          telemetry,
		MetricsForward:     metricsForward,
		LogsStorage:        logsStorage,
		Analytics:          newAnalyticsAPI(ops, st, obs, cfg.DataDir, obs.UX()),
		SchedulingActivity: ops.sched,
		CardHealth:         a.cards,
		Experience:         experienceLauncher(cfg, log),
		UsageReport:        a.usage,
		Notices:            a.notices,
		AI:                 ai,
		CatalogTemplates:   catalogTemplates{store: st, probe: templateProbe(px)},
		AuthSigner:         jwtSigner,
		AISecretbox:        box,
		Benchmarks:         api.BenchmarkHooks{ArtifactDir: filepath.Join(cfg.DataDir, "benchmark-artifacts"), Executions: a.benchmarks},
		Recovery:           recoverer,
		Diagnostics:        diag,
	}
	if err := startExtensions(cfg, a, master, &apiDeps); err != nil {
		return nil, err
	}
	handler := a.apiRouter(apiDeps, auth.SessionPolicy{IdleTimeout: cfg.SessionIdleTimeout, MaxLifetime: cfg.SessionMaxLifetime, Proxies: proxies, Cookie: cfg.sessionCookie()})
	a.scaleReplicas = planning.Scaling{Store: st, Resolve: networks.Resolve, Online: h.Online, UCXNetlinkHang: h.UCXNetlinkHang}.ScaleScheduled
	handler = api.WithSecurityHeaders(proxies, accesslog.HandlerFor(log, cfg.DataDir, a.routeByFunction(cfg.experienceGuard(handler))))

	// No read/write timeouts: the agent WS and SSE are long-lived. The WS
	// route bypasses these via hijacking; SSE flushes keepalives.
	a.http = &http.Server{Handler: handler}
	return a, nil
}

// Run starts the HTTP server and background loops, blocking until ctx is done.
func (a *App) Run(ctx context.Context) error {
	ctx, finish, err := a.lifetime.begin(ctx)
	if err != nil {
		return err
	}
	defer finish()
	tlsConfig, err := a.cfg.listenerTLS()
	if err != nil {
		return err
	}
	// Bind before starting any background loops. This makes a failed bind a
	// synchronous startup error and, for Addr :0, publishes the real port before
	// the first agent is started by an in-process harness.
	lns, err := a.listenPublic()
	if err != nil {
		return err
	}
	a.lnMu.Lock()
	if a.lns != nil {
		a.lnMu.Unlock()
		closeAll(lns)
		return errors.New("server app already running")
	}
	// net/http marks a Server as permanently shut down after Shutdown. Build a
	// fresh wrapper on every Run so a test harness (and an embeddable caller)
	// can restart the same assembled app on its existing store and handler.
	handler := a.http.Handler
	tracked, waitRequests := trackRunRequests(ctx, handler)
	httpServer := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { tracked.ServeHTTP(w, withArrival(r)) }), ConnContext: connFunctions, TLSConfig: tlsConfig}
	a.http = httpServer
	defer func() { a.http.Handler = handler }()
	a.lns = lns
	a.lnMu.Unlock()
	a.hub.StartSessions()
	a.proxy.Start()
	defer a.proxy.Close()
	defer func() {
		closeAll(lns)
		a.lnMu.Lock()
		a.lns = nil
		a.lnMu.Unlock()
	}()
	errc := make(chan error, len(lns)+1)

	// The public entry point's connector service (`aiseed expose`) runs on
	// its own and forwards to what this server really bound.
	if err := expose.RecordServerOrigin(a.cfg.DataDir, exposeOrigin(lns)); err != nil {
		a.log.Warn("cannot record the listening address for `aiseed expose`", "err", err)
	}
	workers := a.startBusinessWorkers(ctx)

	var serving backgroundGroup
	defer serving.wait()
	for _, ln := range lns {
		serving.start(func() {
			a.log.Info("server listening", "addr", ln.Addr().String(), "functions", ln.functions)
			var err error
			if tlsConfig != nil && publicTLSListener(ln) {
				err = httpServer.ServeTLS(ln, "", "")
			} else {
				err = httpServer.Serve(ln)
			}
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- err
			}
		})
	}

	select {
	case <-ctx.Done():
		a.log.Info("shutting down")
		err = nil
	case err = <-errc:
	}
	a.lifetime.stop()
	a.stopRun(lns, waitRequests, workers)
	return err
}
