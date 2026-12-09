package app

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"aiseed.ai/aiseed/internal/server/api"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/logsvl"
	"aiseed.ai/aiseed/internal/server/store"
)

// logsStorageService is api.LogsStorageService. VictoriaLogs is the only log
// store (ADR 0086), so the setting selects its source: the bundled child
// process or one external endpoint (ADR 0087).
type logsStorageService struct {
	cfg      Config
	store    *store.Store
	vl       *logsvl.Reader
	victoria *victoriaManager
	log      *slog.Logger

	mu sync.Mutex // serializes updates
	// settingErr is why the stored setting could not be applied; "" when
	// it was.
	settingErr string
}

// newLogsStorage carries the startup-applied setting. App.New has already
// started the bundled child when the resolved mode is local and configured
// logsvl; this constructor only records a setting that could not be read.
func newLogsStorage(cfg Config, st *store.Store, vl *logsvl.Reader, victoria *victoriaManager, log *slog.Logger) *logsStorageService {
	m := &logsStorageService{cfg: cfg, store: st, vl: vl, victoria: victoria, log: log}
	if _, err := st.LogsStorage(); err != nil {
		m.settingErr = err.Error()
	}
	return m
}

// resolveLogsEndpointMode is the pure first phase of log startup resolution.
// See resolveMetricsEndpointMode for the precedence and legacy behavior.
func resolveLogsEndpointMode(cfg *Config, st *store.Store) (string, map[string]string, endpointMode) {
	stored, err := st.LogsStorage()
	if err == nil {
		switch stored.Mode {
		case store.StorageModeLocal:
			return "", nil, endpointModeLocal
		case store.StorageModeExternal:
			if stored.Endpoint != "" {
				return stored.Endpoint, forwardHeaders(stored.Headers), endpointModeStored
			}
			return "", nil, endpointModeUnset
		case "":
			if stored.Endpoint != "" {
				return stored.Endpoint, forwardHeaders(stored.Headers), endpointModeStored
			}
		default:
			return "", nil, endpointModeUnset
		}
	}
	if cfg.LogsVictoriaLogsURL != "" {
		return cfg.LogsVictoriaLogsURL, cfg.LogsVictoriaLogsHeaders, endpointModeConfig
	}
	if err != nil {
		return "", nil, endpointModeUnset
	}
	return "", nil, endpointModeLocal
}

func resolveLogsEndpoint(cfg *Config, st *store.Store) (string, map[string]string, error) {
	ep, headers, mode := resolveLogsEndpointMode(cfg, st)
	switch mode {
	case endpointModeStored, endpointModeConfig, endpointModeLocal:
		return ep, headers, nil
	default:
		return "", nil, errors.New("logs storage setting: the saved mode is invalid")
	}
}

type logsRuntime struct {
	stored   store.LogsStorage
	endpoint string
	headers  map[string]string
	mode     string
}

func (m *logsStorageService) runtime() logsRuntime {
	stored, _ := m.store.LogsStorage()
	out := logsRuntime{stored: stored}
	switch {
	case stored.Mode == store.StorageModeLocal:
		out.mode = store.StorageModeLocal
		out.endpoint = m.victoria.logsEndpoint()
	case stored.Mode == store.StorageModeExternal:
		out.mode = store.StorageModeExternal
		out.endpoint = stored.Endpoint
		out.headers = forwardHeaders(stored.Headers)
	case stored.Endpoint != "":
		out.mode = store.StorageModeExternal
		out.endpoint = stored.Endpoint
		out.headers = forwardHeaders(stored.Headers)
	case m.cfg.LogsVictoriaLogsURL != "":
		out.mode = storageModeConfig
		out.endpoint = m.cfg.LogsVictoriaLogsURL
		out.headers = m.cfg.LogsVictoriaLogsHeaders
	default:
		out.mode = store.StorageModeLocal
		out.endpoint = m.victoria.logsEndpoint()
	}
	return out
}

func (m *logsStorageService) Forward() dto.LogsStorage {
	stored, err := m.store.LogsStorage()
	runtime := m.runtime()
	endpoint := stored.Endpoint
	if runtime.mode == storageModeConfig {
		endpoint = runtime.endpoint
	}
	out := dto.LogsStorage{Mode: runtime.mode, Endpoint: endpoint, Headers: []dto.TelemetryHeaderName{}}
	for _, h := range stored.Headers {
		out.Headers = append(out.Headers, dto.TelemetryHeaderName{Name: h.Name})
	}
	st := m.vl.WriteStats()
	out.Status = dto.LogsStorageStatus{
		Appended: st.Appended, Spooled: st.Spooled, Replayed: st.Replayed,
		SpoolDropped: st.SpoolDropped, Dropped: st.Dropped,
		SpoolBytes: st.SpoolBytes, SpoolFiles: st.SpoolFiles,
		Degraded: st.Degraded,
	}
	if u, e := logsvl.InsertURL(runtime.endpoint); e == nil {
		out.Status.InsertURL = u
	}
	m.mu.Lock()
	out.Status.SettingError = m.settingErr
	m.mu.Unlock()
	if err != nil {
		out.Status.SettingError = err.Error()
	}
	return out
}

func (m *logsStorageService) UpdateForward(ctx context.Context, update dto.LogsStorageUpdate) (dto.LogsStorage, error) {
	m.mu.Lock()
	next, runtime, started, err := m.prepareUpdate(ctx, update)
	if err == nil {
		err = m.store.SetLogsStorage(next)
	}
	if err == nil {
		if err = m.vl.Configure(runtime.endpoint, runtime.headers); err == nil {
			m.settingErr = ""
		} else {
			m.settingErr = err.Error()
		}
	}
	if err != nil && started {
		m.stopStartedLogs()
	}
	if err == nil && next.Mode == store.StorageModeExternal {
		m.stopLocalLogs()
	}
	m.mu.Unlock()
	if err != nil {
		return dto.LogsStorage{}, err
	}
	return m.Forward(), nil
}

func (m *logsStorageService) TestForward(ctx context.Context, update dto.LogsStorageUpdate) (dto.LogsStorageTest, error) {
	m.mu.Lock()
	next, err := m.draft(update)
	m.mu.Unlock()
	if err != nil {
		return dto.LogsStorageTest{}, err
	}
	endpoint, headers := next.Endpoint, forwardHeaders(next.Headers)
	if next.Mode == store.StorageModeLocal {
		endpoint = m.victoria.logsEndpoint()
		headers = nil
		if endpoint == "" {
			return dto.LogsStorageTest{}, &api.LogsStorageError{
				Code:     api.ErrorLogsStorageLocalUnavailable,
				Fallback: "the bundled victoria-logs process is not running",
			}
		}
	}
	res := m.vl.Test(ctx, endpoint, headers)
	u, _ := logsvl.InsertURL(endpoint)
	out := dto.LogsStorageTest{OK: res == nil, InsertURL: u}
	if res != nil {
		out.Error = res.Error()
	}
	return out, nil
}

// prepareUpdate resolves a PUT body, and starts the bundled child for an
// explicit local switch. The caller holds m.mu.
func (m *logsStorageService) prepareUpdate(ctx context.Context, update dto.LogsStorageUpdate) (store.LogsStorage, logsRuntime, bool, error) {
	next, err := m.draft(update)
	if err != nil {
		return next, logsRuntime{}, false, err
	}
	if next.Mode != store.StorageModeLocal {
		return next, logsRuntime{stored: next, endpoint: next.Endpoint, headers: forwardHeaders(next.Headers), mode: store.StorageModeExternal}, false, nil
	}
	endpoint, started, err := m.victoria.ensureLogsLocal(ctx)
	if err != nil {
		return next, logsRuntime{}, false, &api.LogsStorageError{
			Code:     api.ErrorLogsStorageLocalUnavailable,
			Fallback: err.Error(),
		}
	}
	return next, logsRuntime{stored: next, endpoint: endpoint, mode: store.StorageModeLocal}, started, nil
}

// draft turns an update into the setting to store. Local keeps the old
// external endpoint and headers so the operator can switch back later. The
// caller holds m.mu.
func (m *logsStorageService) draft(update dto.LogsStorageUpdate) (store.LogsStorage, error) {
	current, err := m.store.LogsStorage()
	if err != nil {
		return store.LogsStorage{}, err
	}
	mode := store.StorageModeExternal
	if update.Mode != nil {
		mode = strings.TrimSpace(*update.Mode)
		switch mode {
		case store.StorageModeLocal:
			return store.LogsStorage{
				Mode:     store.StorageModeLocal,
				Endpoint: current.Endpoint,
				Headers:  current.Headers,
			}, nil
		case store.StorageModeExternal:
		default:
			return store.LogsStorage{}, &api.LogsStorageError{
				Code:     api.ErrorLogsStorageModeInvalid,
				Fallback: "mode must be local or external",
			}
		}
	}

	next := store.LogsStorage{Mode: mode, Endpoint: strings.TrimSpace(update.Endpoint)}
	seen := map[string]bool{}
	for _, h := range update.Headers {
		name := strings.TrimSpace(h.Name)
		if seen[strings.ToLower(name)] {
			return next, &api.LogsStorageError{Code: api.ErrorLogsStorageHeaderInvalid, Fallback: "header " + name + " is given twice", Params: map[string]any{"name": name}}
		}
		seen[strings.ToLower(name)] = true
		value, found := "", false
		if h.Value != nil {
			value, found = *h.Value, true
		} else {
			for _, s := range current.Headers {
				if strings.EqualFold(s.Name, name) {
					value, found = s.Value, true
				}
			}
		}
		if !found {
			return next, &api.LogsStorageError{Code: api.ErrorTelemetryHeaderValueRequired, Fallback: "header " + name + " needs a value", Params: map[string]any{"name": name}}
		}
		next.Headers = append(next.Headers, store.TelemetryHeader{Name: name, Value: value})
	}
	if err := logsvl.ValidateEndpoint(next.Endpoint); err != nil {
		var ce *logsvl.ConfigError
		if errors.As(err, &ce) {
			return next, &api.LogsStorageError{Code: api.ErrorLogsStorageEndpointInvalid, Fallback: ce.Msg}
		}
		return next, err
	}
	if err := logsvl.ValidateHeaders(forwardHeaders(next.Headers)); err != nil {
		var ce *logsvl.ConfigError
		if !errors.As(err, &ce) {
			return next, err
		}
		return next, &api.LogsStorageError{Code: api.ErrorLogsStorageHeaderInvalid, Fallback: ce.Msg, Params: map[string]any{"name": ce.Header}}
	}
	return next, nil
}

func (m *logsStorageService) stopStartedLogs() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.victoria.stopLogs(ctx); err != nil && m.log != nil {
		m.log.Warn("newly started victoria-logs did not stop cleanly", "err", err)
	}
}

func (m *logsStorageService) stopLocalLogs() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.victoria.stopLogs(ctx); err != nil && m.log != nil {
		m.log.Warn("victoria-logs child did not stop cleanly after switching to the external endpoint", "err", err)
	}
}

// startLogsStorage wires the log storage setting service to the one log
// store (ADR 0086): the ingest pipeline already writes the store directly,
// so the service only carries the setting and the write-side status.
func (a *App) startLogsStorage() {
	a.logsStorage = newLogsStorage(a.cfg, a.store, a.logsVL, a.victoria, a.log)
}
