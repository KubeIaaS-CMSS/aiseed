package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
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

// victoriaManager owns the zero or two child processes the server started
// (ADR 0087). It is nil when both stores run on external endpoints — the
// server never starts a local child alongside a configured external one.
type victoriaManager struct {
	vm *victoriaproc.Proc
	vl *victoriaproc.Proc
}

// Endpoint returns the VM child's endpoint, or "" when none was started.
func (m *victoriaManager) metricsEndpoint() string {
	if m == nil || m.vm == nil {
		return ""
	}
	return m.vm.Endpoint()
}

func (m *victoriaManager) logsEndpoint() string {
	if m == nil || m.vl == nil {
		return ""
	}
	return m.vl.Endpoint()
}

// RestartMetrics restarts the VM child with a new retention and disk space
// floor. No-op when the store runs on an external endpoint.
func (m *victoriaManager) restartMetrics(ctx context.Context, days int, minFreeDiskMB int) error {
	if m == nil || m.vm == nil {
		return nil
	}
	minFreeBytes := int64(minFreeDiskMB) << 20
	return m.vm.RestartWith(ctx, time.Duration(days)*24*time.Hour, minFreeBytes, m.vm.ExtraArgs())
}

// RestartLogs restarts the VL child with a new retention and disk space floor.
// No-op when the store runs on an external endpoint.
func (m *victoriaManager) restartLogs(ctx context.Context, days int, minFreeDiskMB int) error {
	if m == nil || m.vl == nil {
		return nil
	}
	minFreeBytes := int64(minFreeDiskMB) << 20
	return m.vl.RestartWith(ctx, time.Duration(days)*24*time.Hour, minFreeBytes, m.vl.ExtraArgs())
}

// Stop terminates both child processes in the order ADR 0087 prescribes:
// metrics first (stop the producer before the consumer), then logs.
func (m *victoriaManager) stop(ctx context.Context) {
	if m == nil {
		return
	}
	if m.vm != nil {
		if err := m.vm.Stop(ctx); err != nil {
			slog.Warn("victoria-metrics child did not stop cleanly", "err", err)
		}
	}
	if m.vl != nil {
		if err := m.vl.Stop(ctx); err != nil {
			slog.Warn("victoria-logs child did not stop cleanly", "err", err)
		}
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

// startVictoriaProcesses starts the local VM and/or VL child processes when
// neither an external endpoint (stored setting) nor server.yaml configures
// one (ADR 0087 decision 1, phase B). It returns a manager the App owns and
// stops in release.
//
// retention comes from the data retention setting so the child starts with
// the value the console shows; a zero or missing setting defaults to 30
// days, matching monitorWindowMax.
func startVictoriaProcesses(ctx context.Context, cfg Config, st *store.Store, log *slog.Logger) (*victoriaManager, error) {
	vmEndpoint, _, vmMode := resolveMetricsEndpointMode(&cfg, st)
	vlEndpoint, _, vlMode := resolveLogsEndpointMode(&cfg, st)

	var mgr victoriaManager

	if vmMode == endpointModeLocal {
		bin := binaryPath(cfg.DataDir, victoriaproc.Metrics)
		if bin == "" {
			return nil, fmt.Errorf("no external metrics endpoint configured and no bundled victoria-metrics binary found in %s/victoria-bin — set metrics_victoriametrics_url in server.yaml or install the binary", cfg.DataDir)
		}
		port := cfg.VictoriaMetricsPort
		if port <= 0 {
			port = defaultVMPort
		}
		r := st.DataRetention(store.DefaultDataRetention(cfg.MetricsRetention, serverTimeZone()))
		_, vmDays := retentionDays(r)
		minFreeBytes := int64(r.MinFreeDiskSpaceMB) << 20
		if minFreeBytes <= 0 {
			minFreeBytes = 10 << 30 // 10 GB default
		}
		proc, err := victoriaproc.Start(ctx, victoriaproc.Options{
			Kind: victoriaproc.Metrics, Binary: bin,
			DataDir:               filepath.Join(cfg.DataDir, "victoria-data", "vm"),
			Retention:             time.Duration(vmDays) * 24 * time.Hour,
			Port:                  port, Logger: log,
			MinFreeDiskSpaceBytes: minFreeBytes,
			ExtraArgs:             vmExtraArgs,
		})
		if err != nil {
			return nil, fmt.Errorf("start bundled victoria-metrics: %w", err)
		}
		mgr.vm = proc
		vmEndpoint = proc.Endpoint()
		log.Info("started bundled victoria-metrics", "port", proc.Port(), "retention_days", vmDays)
	}

	if vlMode == endpointModeLocal {
		bin := binaryPath(cfg.DataDir, victoriaproc.Logs)
		if bin == "" {
			if mgr.vm != nil {
				_ = mgr.vm.Stop(ctx)
			}
			return nil, fmt.Errorf("no external log endpoint configured and no bundled victoria-logs binary found in %s/victoria-bin — set logs_victorialogs_url in server.yaml or install the binary", cfg.DataDir)
		}
		port := cfg.VictoriaLogsPort
		if port <= 0 {
			port = defaultVLPort
		}
		r := st.DataRetention(store.DefaultDataRetention(cfg.MetricsRetention, serverTimeZone()))
		vlDays, _ := retentionDays(r)
		minFreeBytes := int64(r.MinFreeDiskSpaceMB) << 20
		if minFreeBytes <= 0 {
			minFreeBytes = 10 << 30 // 10 GB default
		}
		proc, err := victoriaproc.Start(ctx, victoriaproc.Options{
			Kind: victoriaproc.Logs, Binary: bin,
			DataDir:               filepath.Join(cfg.DataDir, "victoria-data", "vl"),
			Retention:             time.Duration(vlDays) * 24 * time.Hour,
			Port:                  port, Logger: log,
			MinFreeDiskSpaceBytes: minFreeBytes,
			ExtraArgs:             vlExtraArgs,
		})
		if err != nil {
			if mgr.vm != nil {
				_ = mgr.vm.Stop(ctx)
			}
			return nil, fmt.Errorf("start bundled victoria-logs: %w", err)
		}
		mgr.vl = proc
		vlEndpoint = proc.Endpoint()
		log.Info("started bundled victoria-logs", "port", proc.Port(), "retention_days", vlDays)
	}

	// When local processes were started, the endpoint is known here. When
	// they were not (stored/config mode), vmEndpoint/vlEndpoint already
	// hold the external URL. Either way, nothing more to do — the caller
	// wires the endpoint into tsdbvm/logsvl.
	_ = vmEndpoint
	_ = vlEndpoint
	return &mgr, nil
}
