package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"aiseed.ai/aiseed/internal/debuglog"
	"aiseed.ai/aiseed/internal/securefile"
	"aiseed.ai/aiseed/internal/server/api"
	"aiseed.ai/aiseed/internal/server/bus"

	"aiseed.ai/aiseed/internal/server/diagnostics"
	"aiseed.ai/aiseed/internal/server/hub"
	"aiseed.ai/aiseed/internal/server/logstore"
	"aiseed.ai/aiseed/internal/server/logsvl"
	"aiseed.ai/aiseed/internal/server/proxy"
	"aiseed.ai/aiseed/internal/server/selfinstall"
	"aiseed.ai/aiseed/internal/server/store"
)

// newDiagnostics is the installation's debug sessions and diagnostics
// collections, kept under <data>/diagnostics: the gateway records the
// sessions' requests, and collections read the stores and the log file. A
// server built without a debug tee (tests, embedding) runs without them: the
// result is then a nil interface, which the API reads as "off".
func newDiagnostics(cfg Config, st *store.Store, h *hub.Hub, obs *observability, px *proxy.Proxy, log *slog.Logger) api.Diagnostics {
	if cfg.DebugLog == nil {
		return nil
	}
	m := diagnostics.NewManager(filepath.Join(cfg.DataDir, "diagnostics"), cfg.DebugLog, h, diagnosticsScope{st}, log)
	px.SetRequestRecorder(m)
	m.SetSources(diagnosticsSources{st: st, hub: h, logs: obs.Logs(), ux: obs.UX(), logFile: cfg.LogFile, dataDir: cfg.DataDir, backupsDir: installBackupsDir(cfg)})
	return m
}

// installBackupsDir is the upgrade backups directory of the installation
// whose server.yaml this is; empty without one, or before any upgrade made it.
func installBackupsDir(cfg Config) string {
	if cfg.ConfigPath == "" {
		return ""
	}
	dir := selfinstall.NewLayout(selfinstall.DirOfConfig(cfg.ConfigPath), cfg.DataDir, "").BackupsDir
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	return dir
}

// diagnosticsScope resolves a debug session's scope against the store.
type diagnosticsScope struct{ st *store.Store }

// DeploymentNodes are the nodes the deployments' instances are on: one read
// per deployment, bounded by what an administrator picks.
func (s diagnosticsScope) DeploymentNodes(ids []uint) ([]string, error) {
	seen := map[uint]bool{}
	var out []string
	for _, id := range ids {
		instances, err := s.st.InstancesForDeployment(id)
		if err != nil {
			return nil, err
		}
		for _, inst := range instances {
			if inst.NodeID == 0 || seen[inst.NodeID] {
				continue
			}
			seen[inst.NodeID] = true
			if node, err := s.st.NodeByID(inst.NodeID); err == nil {
				out = append(out, node.UUID)
			}
		}
	}
	return out, nil
}

func (s diagnosticsScope) UnknownDeployment(ids []uint) (uint, bool) {
	for _, id := range ids {
		if _, err := s.st.GetDeployment(id); err != nil {
			return id, true
		}
	}
	return 0, false
}

func (s diagnosticsScope) UnknownNode(uuids []string) (string, bool) {
	for _, uuid := range uuids {
		if _, err := s.st.NodeByUUID(uuid); err != nil {
			return uuid, true
		}
	}
	return "", false
}

// OfflineDiagnosticsRequest is a collection made without the server running
// (aiseed support-bundle): the data directory's databases and the log file
// are read directly; no node can be asked, so each named node is recorded as
// offline.
type OfflineDiagnosticsRequest struct {
	DataDir string
	DBPath  string
	LogFile string
	// LogsVictoriaLogsURL/Headers mirror server.yaml (ADR 0086): an offline
	// collection on a VL deployment reads logs from there, the same as the
	// running server would.
	LogsVictoriaLogsURL       string
	LogsVictoriaLogsHeaders   map[string]string
	OutboundAllowPrivateHosts []string
	// WorkDir is where the collection is staged and packed; empty means the
	// data directory's diagnostics/bundles, which a full disk refuses.
	WorkDir string
	Request diagnostics.BundleRequest
	// Extensions are the build's modules: their migrations run when the
	// store opens, as they do in New.
	Extensions Extensions
}

// CollectDiagnosticsOffline builds the collection and answers its archive.
func CollectDiagnosticsOffline(ctx context.Context, in OfflineDiagnosticsRequest, log *slog.Logger, policies ...securefile.Policy) (diagnostics.Bundle, string, error) {
	st, err := store.OpenWith(in.DBPath, bus.New(), store.OpenOptions{Policies: policies, Extensions: MigrationSets(in.Extensions)})
	if err != nil {
		return diagnostics.Bundle{}, "", err
	}
	defer st.Close()
	// The offline collection reads logs and request records only: the
	// metrics store stays nil (ADR 0085 — there is no local metrics.db to
	// open, and the bundle does not read VM). Logs come from VictoriaLogs
	// when the deployment configured it (ADR 0086); there is no logs.db to
	// fall back to.
	var logs logstore.Store
	vlURL, vlHeaders := "", map[string]string(nil)
	stored, readErr := st.LogsStorage()
	switch {
	case readErr != nil:
		vlURL, vlHeaders = in.LogsVictoriaLogsURL, in.LogsVictoriaLogsHeaders
	case stored.Mode == store.StorageModeLocal:
		// An offline collector cannot start the bundled child, and the old
		// external endpoint is only retained for a later switch back.
	case stored.Mode == store.StorageModeExternal:
		if stored.Endpoint == "" {
			return diagnostics.Bundle{}, "", errors.New("logs storage setting: external mode has no endpoint")
		}
		vlURL = stored.Endpoint
		vlHeaders = make(map[string]string, len(stored.Headers))
		for _, h := range stored.Headers {
			vlHeaders[h.Name] = h.Value
		}
	case stored.Mode == "" && stored.Endpoint != "":
		vlURL = stored.Endpoint
		vlHeaders = make(map[string]string, len(stored.Headers))
		for _, h := range stored.Headers {
			vlHeaders[h.Name] = h.Value
		}
	case stored.Mode == "":
		vlURL, vlHeaders = in.LogsVictoriaLogsURL, in.LogsVictoriaLogsHeaders
	default:
		return diagnostics.Bundle{}, "", errors.New("logs storage setting: the saved mode is invalid")
	}
	if vlURL != "" {
		r := logsvl.New(logsvl.Options{
			Timeout: 10 * time.Second,
			ReadPrivateHosts: func() []string {
				return in.OutboundAllowPrivateHosts
			},
		})
		if err := r.Configure(vlURL, vlHeaders); err != nil {
			return diagnostics.Bundle{}, "", fmt.Errorf("logs_victorialogs_url: %w", err)
		}
		defer r.Close()
		logs = r
	}
	obs, err := openObservability(in.DataDir, nil, logs)
	if err != nil {
		return diagnostics.Bundle{}, "", err
	}
	defer obs.Close()
	m := diagnostics.NewManager(filepath.Join(in.DataDir, "diagnostics"), debuglog.New(slog.DiscardHandler), offlineNodes{}, diagnosticsScope{st}, log)
	m.SetSources(diagnosticsSources{st: st, logs: obs.Logs(), ux: obs.UX(), logFile: in.LogFile, dataDir: in.DataDir})
	if in.WorkDir != "" {
		m.SetBundleDir(in.WorkDir)
	}
	return m.CollectNow(ctx, in.Request)
}

// offlineNodes answers for a server that is not running: no node is reached.
type offlineNodes struct{}

func (offlineNodes) Online(string) bool { return false }

func (offlineNodes) CallNode(context.Context, string, string, any) (json.RawMessage, error) {
	return nil, errors.New("the server is not running")
}
