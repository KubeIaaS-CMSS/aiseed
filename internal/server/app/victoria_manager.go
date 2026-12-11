package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/victoriaproc"
)

// Default VictoriaMetrics / VictoriaLogs loopback ports (ADR 0087). The
// values match the docker demo ports so an operator migrating from the demo
// keeps the same addresses.
const (
	defaultVMPort = 19428
	defaultVLPort = 19429
)

// victoriaManager owns the zero or two child processes (ADR 0087). It is
// mutable at runtime: saving a storage mode may start or stop one child while
// the other keeps running.
type victoriaManager struct {
	mu    sync.Mutex
	cfg   Config
	store *store.Store
	log   *slog.Logger
	vm    *victoriaproc.Proc
	vl    *victoriaproc.Proc
}

// victoriaHost is the child-process side a storage setting drives: start one
// on an explicit local switch, stop it after an external one is active. The
// manager below is the only production implementation; the settings services
// hold this interface so a test can observe the order without a VM/VL binary.
type victoriaHost interface {
	metricsEndpoint() string
	logsEndpoint() string
	ensureMetricsLocal(ctx context.Context) (endpoint string, started bool, err error)
	ensureLogsLocal(ctx context.Context) (endpoint string, started bool, err error)
	stopMetrics(ctx context.Context) error
	stopLogs(ctx context.Context) error
}

// Endpoint returns the VM child's endpoint, or "" when none was started.
func (m *victoriaManager) metricsEndpoint() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.vm == nil {
		return ""
	}
	return m.vm.Endpoint()
}

func (m *victoriaManager) logsEndpoint() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.vl == nil {
		return ""
	}
	return m.vl.Endpoint()
}

// ensureMetricsLocal starts the bundled VM when needed and reports whether
// this call started it. An already-running child is reused.
func (m *victoriaManager) ensureMetricsLocal(ctx context.Context) (string, bool, error) {
	if m == nil {
		return "", false, errors.New("the VictoriaMetrics manager is not configured")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.vm != nil {
		if endpoint := m.vm.Endpoint(); endpoint != "" {
			return endpoint, false, nil
		}
	}
	proc, err := m.startMetrics(ctx)
	if err != nil {
		return "", false, err
	}
	return proc.Endpoint(), true, nil
}

// ensureLogsLocal starts the bundled VL when needed and reports whether this
// call started it. An already-running child is reused.
func (m *victoriaManager) ensureLogsLocal(ctx context.Context) (string, bool, error) {
	if m == nil {
		return "", false, errors.New("the VictoriaLogs manager is not configured")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.vl != nil {
		if endpoint := m.vl.Endpoint(); endpoint != "" {
			return endpoint, false, nil
		}
	}
	proc, err := m.startLogs(ctx)
	if err != nil {
		return "", false, err
	}
	return proc.Endpoint(), true, nil
}

// RestartMetrics restarts the VM child with a new retention and disk space
// floor. No-op when the store runs on an external endpoint.
func (m *victoriaManager) restartMetrics(ctx context.Context, days int, minFreeDiskMB int) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.vm == nil {
		return nil
	}
	minFreeBytes := int64(minFreeDiskMB) << 20
	return m.vm.RestartWith(ctx, time.Duration(days)*24*time.Hour, minFreeBytes, m.vm.ExtraArgs())
}

// RestartLogs restarts the VL child with a new retention and disk space floor.
// No-op when the store runs on an external endpoint.
func (m *victoriaManager) restartLogs(ctx context.Context, days int, minFreeDiskMB int) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.vl == nil {
		return nil
	}
	minFreeBytes := int64(minFreeDiskMB) << 20
	return m.vl.RestartWith(ctx, time.Duration(days)*24*time.Hour, minFreeBytes, m.vl.ExtraArgs())
}

// stopMetrics stops the VM child and forgets it. Switching to an external
// endpoint calls this only after the new endpoint is active.
func (m *victoriaManager) stopMetrics(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	proc := m.vm
	if proc == nil {
		return nil
	}
	if err := proc.Stop(ctx); err != nil {
		return err
	}
	m.vm = nil
	return nil
}

func (m *victoriaManager) stopLogs(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	proc := m.vl
	if proc == nil {
		return nil
	}
	if err := proc.Stop(ctx); err != nil {
		return err
	}
	m.vl = nil
	return nil
}

// Stop terminates both child processes in the order ADR 0087 prescribes:
// metrics first (stop the producer before the consumer), then logs.
func (m *victoriaManager) stop(ctx context.Context) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.vm != nil {
		if err := m.vm.Stop(ctx); err != nil {
			if m.log != nil {
				m.log.Warn("victoria-metrics child did not stop cleanly", "err", err)
			}
		}
		m.vm = nil
	}
	if m.vl != nil {
		if err := m.vl.Stop(ctx); err != nil {
			if m.log != nil {
				m.log.Warn("victoria-logs child did not stop cleanly", "err", err)
			}
		}
		m.vl = nil
	}
}

// retentionDays reads the VM/VL retention from the data retention setting,
// falling back to 30 when the setting is zero or missing.
func retentionDays(r store.DataRetention) (vmDays, vlDays int) {
	vmDays, vlDays = r.VMRetentionDays, r.VLRetentionDays
	if vmDays <= 0 {
		vmDays = 30
	}
	if vlDays <= 0 {
		vlDays = 30
	}
	return
}

// binaryPath finds the VictoriaMetrics or VictoriaLogs binary under
// DataDir/victoria-bin (ADR 0087). The install flow strips the platform
// suffix so the names are stable: "victoria-metrics" and "victoria-logs".
// Returns "" when no binary is present — the caller treats that as "no
// local mode" and falls back to requiring an external endpoint.
func binaryPath(dataDir, kind string) string {
	name := "victoria-metrics"
	if kind == victoriaproc.Logs {
		name = "victoria-logs"
	}
	path := filepath.Join(dataDir, "victoria-bin", name)
	if info, err := os.Stat(path); err != nil || info.IsDir() {
		return ""
	}
	return path
}

// vlExtraArgs are the VictoriaLogs-specific flags (ADR 0087). These are
// production-tuned defaults; they are not user-configurable through the UI
// (only -retentionPeriod and -storage.minFreeDiskSpaceBytes are).
// VL-only flags: -retention.maxDiskUsagePercent, -insert.maxLineSizeBytes,
// -loggerTimezone (VM does not support these).
var vlExtraArgs = []string{
	"-retention.maxDiskUsagePercent=85",
	"-memory.allowedPercent=60",
	"-maxConcurrentInserts=64",
	"-insert.maxQueueDuration=30s",
	"-insert.maxLineSizeBytes=512KB",
	"-inmemoryDataFlushInterval=5s",
	"-search.maxConcurrentRequests=16",
	"-search.maxQueueDuration=10s",
	"-search.maxQueryDuration=30s",
	"-search.logSlowQueryDuration=2s",
	"-futureRetention=2d",
	"-maxBackfillAge=0",
	"-loggerFormat=json",
	"-loggerLevel=INFO",
	"-loggerTimezone=Asia/Shanghai",
	"-http.idleConnTimeout=1m",
	"-http.connTimeout=2m",
	"-http.maxGracefulShutdownDuration=15s",
	"-http.shutdownDelay=3s",
}

// vmExtraArgs are the VictoriaMetrics-specific flags (ADR 0087). VM does not
// support -retention.maxDiskUsagePercent or -insert.maxLineSizeBytes; the
// disk usage limit is enforced via -storage.minFreeDiskSpaceBytes instead
// (passed separately in Options).
var vmExtraArgs = []string{
	"-memory.allowedPercent=60",
	"-maxConcurrentInserts=64",
	"-insert.maxQueueDuration=30s",
	"-inmemoryDataFlushInterval=5s",
	"-search.maxConcurrentRequests=16",
	"-search.maxQueueDuration=10s",
	"-search.maxQueryDuration=30s",
	"-search.logSlowQueryDuration=2s",
	"-futureRetention=2d",
	"-loggerFormat=json",
	"-loggerLevel=INFO",
	"-loggerTimezone=Asia/Shanghai",
	"-http.idleConnTimeout=1m",
	"-http.connTimeout=2m",
	"-http.maxGracefulShutdownDuration=15s",
	"-http.shutdownDelay=3s",
}

func (m *victoriaManager) startMetrics(ctx context.Context) (*victoriaproc.Proc, error) {
	bin := binaryPath(m.cfg.DataDir, victoriaproc.Metrics)
	if bin == "" {
		return nil, fmt.Errorf("no bundled victoria-metrics binary found in %s/victoria-bin", m.cfg.DataDir)
	}
	port := m.cfg.VictoriaMetricsPort
	if port <= 0 {
		port = defaultVMPort
	}
	r := m.store.DataRetention(store.DefaultDataRetention(m.cfg.MetricsRetention, serverTimeZone()))
	_, vmDays := retentionDays(r)
	minFreeBytes := int64(r.MinFreeDiskSpaceMB) << 20
	if minFreeBytes <= 0 {
		minFreeBytes = 10 << 30
	}
	proc, err := victoriaproc.Start(ctx, victoriaproc.Options{
		Kind: victoriaproc.Metrics, Binary: bin,
		DataDir:   filepath.Join(m.cfg.DataDir, "victoria-data", "vm"),
		Retention: time.Duration(vmDays) * 24 * time.Hour,
		Port:      port, Logger: m.log,
		MinFreeDiskSpaceBytes: minFreeBytes,
		ExtraArgs:             vmExtraArgs,
	})
	if err != nil {
		return nil, fmt.Errorf("start bundled victoria-metrics: %w", err)
	}
	m.vm = proc
	m.log.Info("started bundled victoria-metrics", "port", proc.Port(), "retention_days", vmDays)
	return proc, nil
}

func (m *victoriaManager) startLogs(ctx context.Context) (*victoriaproc.Proc, error) {
	bin := binaryPath(m.cfg.DataDir, victoriaproc.Logs)
	if bin == "" {
		return nil, fmt.Errorf("no bundled victoria-logs binary found in %s/victoria-bin", m.cfg.DataDir)
	}
	port := m.cfg.VictoriaLogsPort
	if port <= 0 {
		port = defaultVLPort
	}
	r := m.store.DataRetention(store.DefaultDataRetention(m.cfg.MetricsRetention, serverTimeZone()))
	vlDays, _ := retentionDays(r)
	minFreeBytes := int64(r.MinFreeDiskSpaceMB) << 20
	if minFreeBytes <= 0 {
		minFreeBytes = 10 << 30
	}
	proc, err := victoriaproc.Start(ctx, victoriaproc.Options{
		Kind: victoriaproc.Logs, Binary: bin,
		DataDir:   filepath.Join(m.cfg.DataDir, "victoria-data", "vl"),
		Retention: time.Duration(vlDays) * 24 * time.Hour,
		Port:      port, Logger: m.log,
		MinFreeDiskSpaceBytes: minFreeBytes,
		ExtraArgs:             vlExtraArgs,
	})
	if err != nil {
		return nil, fmt.Errorf("start bundled victoria-logs: %w", err)
	}
	m.vl = proc
	m.log.Info("started bundled victoria-logs", "port", proc.Port(), "retention_days", vlDays)
	return proc, nil
}

// startVictoriaProcesses starts the local VM and/or VL child processes when
// neither an external endpoint (stored setting) nor server.yaml configures
// one (ADR 0087 decision 1, phase B). It returns a manager the App owns and
// stops in release.
//
// retention comes from the data retention setting so the child starts with
// the value the console shows; a zero or missing setting defaults to 30
// days, matching monitorWindowMax.
func startVictoriaProcesses(ctx context.Context, cfg Config, st *store.Store, log *slog.Logger) (*victoriaManager, error) {
	_, _, vmMode := resolveMetricsEndpointMode(&cfg, st)
	_, _, vlMode := resolveLogsEndpointMode(&cfg, st)
	mgr := &victoriaManager{cfg: cfg, store: st, log: log}

	if vmMode == endpointModeLocal {
		if _, _, err := mgr.ensureMetricsLocal(ctx); err != nil {
			mgr.stop(ctx)
			return nil, fmt.Errorf("no external metrics endpoint configured and %w — set metrics_victoriametrics_url in server.yaml or install the binary", err)
		}
	}

	if vlMode == endpointModeLocal {
		if _, _, err := mgr.ensureLogsLocal(ctx); err != nil {
			mgr.stop(ctx)
			return nil, fmt.Errorf("no external log endpoint configured and %w — set logs_victorialogs_url in server.yaml or install the binary", err)
		}
	}

	return mgr, nil
}
