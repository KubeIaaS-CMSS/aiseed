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
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/tsdbvm"
)

// endpointMode is how a store endpoint was resolved at startup (ADR 0087).
type endpointMode string

const (
	endpointModeStored endpointMode = "stored" // saved setting (external)
	endpointModeConfig endpointMode = "config" // server.yaml (external)
	endpointModeLocal  endpointMode = "local"  // bundled child process
	endpointModeUnset  endpointMode = "unset"  // no valid source
)

const storageModeConfig = "config"

// metricsForwardService is api.MetricsForwardService. VictoriaMetrics is the
// only metrics store (ADR 0085), so the setting selects its source: the
// bundled child process or one external endpoint (ADR 0087).
type metricsForwardService struct {
	cfg      Config
	store    *store.Store
	vm       *tsdbvm.Store
	victoria *victoriaManager
	log      *slog.Logger

	mu sync.Mutex // serializes updates
	// settingErr is why the stored setting could not be applied; "" when
	// it was.
	settingErr string
}

// newMetricsForward carries the startup-applied setting. App.New has already
// started the bundled child when the resolved mode is local and configured
// tsdbvm; this constructor only records a setting that could not be read.
func newMetricsForward(cfg Config, st *store.Store, vm *tsdbvm.Store, victoria *victoriaManager, log *slog.Logger) *metricsForwardService {
	m := &metricsForwardService{cfg: cfg, store: st, vm: vm, victoria: victoria, log: log}
	if _, err := st.MetricsForward(); err != nil {
		m.settingErr = err.Error()
	}
	return m
}

// resolveMetricsEndpointMode is the pure first phase of startup resolution
// (ADR 0087). An explicit local mode wins over server.yaml, so an operator
// can move the deployment back to bundled storage without editing YAML.
func resolveMetricsEndpointMode(cfg *Config, st *store.Store) (string, map[string]string, endpointMode) {
	stored, err := st.MetricsForward()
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
	if cfg.MetricsVictoriaMetricsURL != "" {
		return cfg.MetricsVictoriaMetricsURL, cfg.MetricsVictoriaMetricsHeaders, endpointModeConfig
	}
	if err != nil {
		return "", nil, endpointModeUnset
	}
	return "", nil, endpointModeLocal
}

// resolveMetricsEndpoint picks the metrics store's startup configuration
// (ADR 0085). App.New has already run phase B, so this function only turns a
// local child endpoint into the concrete tsdbvm endpoint.
func resolveMetricsEndpoint(cfg *Config, st *store.Store) (string, map[string]string, error) {
	ep, headers, mode := resolveMetricsEndpointMode(cfg, st)
	switch mode {
	case endpointModeStored, endpointModeConfig, endpointModeLocal:
		return ep, headers, nil
	default:
		return "", nil, errors.New("metrics storage setting: the saved mode is invalid")
	}
}

func forwardHeaders(headers []store.TelemetryHeader) map[string]string {
	out := make(map[string]string, len(headers))
	for _, h := range headers {
		out[h.Name] = h.Value
	}
	return out
}

type metricsRuntime struct {
	stored   store.MetricsForward
	endpoint string
	headers  map[string]string
	mode     string
}

func (m *metricsForwardService) runtime() metricsRuntime {
	stored, _ := m.store.MetricsForward()
	out := metricsRuntime{stored: stored}
	switch {
	case stored.Mode == store.StorageModeLocal:
		out.mode = store.StorageModeLocal
		out.endpoint = m.victoria.metricsEndpoint()
	case stored.Mode == store.StorageModeExternal:
		out.mode = store.StorageModeExternal
		out.endpoint = stored.Endpoint
		out.headers = forwardHeaders(stored.Headers)
	case stored.Endpoint != "":
		out.mode = store.StorageModeExternal
		out.endpoint = stored.Endpoint
		out.headers = forwardHeaders(stored.Headers)
	case m.cfg.MetricsVictoriaMetricsURL != "":
		out.mode = storageModeConfig
		out.endpoint = m.cfg.MetricsVictoriaMetricsURL
		out.headers = m.cfg.MetricsVictoriaMetricsHeaders
	default:
		out.mode = store.StorageModeLocal
		out.endpoint = m.victoria.metricsEndpoint()
	}
	return out
}

func (m *metricsForwardService) Forward() dto.MetricsForward {
	stored, err := m.store.MetricsForward()
	runtime := m.runtime()
	endpoint := stored.Endpoint
	if runtime.mode == storageModeConfig {
		endpoint = runtime.endpoint
	}
	out := dto.MetricsForward{Mode: runtime.mode, Endpoint: endpoint, Headers: []dto.TelemetryHeaderName{}}
	for _, h := range stored.Headers {
		out.Headers = append(out.Headers, dto.TelemetryHeaderName{Name: h.Name})
	}
	st := m.vm.WriteStats()
	out.Status = dto.MetricsForwardStatus{
		Forwarded: st.Forwarded, Spooled: st.Spooled, Replayed: st.Replayed,
		SpoolDropped: st.SpoolDropped, Dropped: st.Dropped,
		Degraded: st.Degraded,
	}
	if u, err := tsdbvm.ImportURL(runtime.endpoint); err == nil {
		out.Status.ImportURL = u
	}
	m.mu.Lock()
	out.Status.SettingError = m.settingErr
	m.mu.Unlock()
	if err != nil {
		out.Status.SettingError = err.Error()
	}
	return out
}

func (m *metricsForwardService) UpdateForward(ctx context.Context, update dto.MetricsForwardUpdate) (dto.MetricsForward, error) {
	m.mu.Lock()
	next, runtime, started, err := m.prepareUpdate(ctx, update)
	if err == nil {
		err = m.store.SetMetricsForward(next)
	}
	if err == nil {
		if err = m.vm.Configure(runtime.endpoint, runtime.headers); err == nil {
			m.settingErr = ""
		} else {
			m.settingErr = err.Error()
		}
	}
	if err != nil && started {
		m.stopStartedMetrics()
	}
	if err == nil && next.Mode == store.StorageModeExternal {
		m.stopLocalMetrics()
	}
	m.mu.Unlock()
	if err != nil {
		return dto.MetricsForward{}, err
	}
	return m.Forward(), nil
}

func (m *metricsForwardService) TestForward(ctx context.Context, update dto.MetricsForwardUpdate) (dto.MetricsForwardTest, error) {
	m.mu.Lock()
	next, err := m.draft(update)
	m.mu.Unlock()
	if err != nil {
		return dto.MetricsForwardTest{}, err
	}
	endpoint, headers := next.Endpoint, forwardHeaders(next.Headers)
	if next.Mode == store.StorageModeLocal {
		endpoint = m.victoria.metricsEndpoint()
		headers = nil
		if endpoint == "" {
			return dto.MetricsForwardTest{}, &api.MetricsForwardError{
				Code:     api.ErrorMetricsForwardLocalUnavailable,
				Fallback: "the bundled victoria-metrics process is not running",
			}
		}
	}
	res := m.vm.Test(ctx, endpoint, headers)
	u, _ := tsdbvm.ImportURL(endpoint)
	out := dto.MetricsForwardTest{OK: res == nil, ImportURL: u}
	if res != nil {
		out.Error = res.Error()
	}
	return out, nil
}

// prepareUpdate resolves a PUT body, and starts the bundled child for an
// explicit local switch. The caller holds m.mu.
func (m *metricsForwardService) prepareUpdate(ctx context.Context, update dto.MetricsForwardUpdate) (store.MetricsForward, metricsRuntime, bool, error) {
	next, err := m.draft(update)
	if err != nil {
		return next, metricsRuntime{}, false, err
	}
	if next.Mode != store.StorageModeLocal {
		return next, metricsRuntime{stored: next, endpoint: next.Endpoint, headers: forwardHeaders(next.Headers), mode: store.StorageModeExternal}, false, nil
	}
	endpoint, started, err := m.victoria.ensureMetricsLocal(ctx)
	if err != nil {
		return next, metricsRuntime{}, false, &api.MetricsForwardError{
			Code:     api.ErrorMetricsForwardLocalUnavailable,
			Fallback: err.Error(),
		}
	}
	return next, metricsRuntime{stored: next, endpoint: endpoint, mode: store.StorageModeLocal}, started, nil
}

// draft turns an update into the setting to store. Local keeps the old
// external endpoint and headers so the operator can switch back later. The
// caller holds m.mu.
func (m *metricsForwardService) draft(update dto.MetricsForwardUpdate) (store.MetricsForward, error) {
	current, err := m.store.MetricsForward()
	if err != nil {
		return store.MetricsForward{}, err
	}
	mode := store.StorageModeExternal
	if update.Mode != nil {
		mode = strings.TrimSpace(*update.Mode)
		switch mode {
		case store.StorageModeLocal:
			return store.MetricsForward{
				Mode:     store.StorageModeLocal,
				Endpoint: current.Endpoint,
				Headers:  current.Headers,
			}, nil
		case store.StorageModeExternal:
		default:
			return store.MetricsForward{}, &api.MetricsForwardError{
				Code:     api.ErrorMetricsForwardModeInvalid,
				Fallback: "mode must be local or external",
			}
		}
	}

	next := store.MetricsForward{Mode: mode, Endpoint: strings.TrimSpace(update.Endpoint)}
	seen := map[string]bool{}
	for _, h := range update.Headers {
		name := strings.TrimSpace(h.Name)
		if seen[strings.ToLower(name)] {
			return next, &api.MetricsForwardError{Code: api.ErrorMetricsForwardHeaderInvalid, Fallback: "header " + name + " is given twice", Params: map[string]any{"name": name}}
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
			return next, &api.MetricsForwardError{Code: api.ErrorTelemetryHeaderValueRequired, Fallback: "header " + name + " needs a value", Params: map[string]any{"name": name}}
		}
		next.Headers = append(next.Headers, store.TelemetryHeader{Name: name, Value: value})
	}
	if err := tsdbvm.ValidateEndpoint(next.Endpoint); err != nil {
		var ce *tsdbvm.ConfigError
		if errors.As(err, &ce) {
			return next, &api.MetricsForwardError{Code: api.ErrorMetricsForwardEndpointInvalid, Fallback: ce.Msg}
		}
		return next, err
	}
	if err := tsdbvm.ValidateHeaders(forwardHeaders(next.Headers)); err != nil {
		var ce *tsdbvm.ConfigError
		if !errors.As(err, &ce) {
			return next, err
		}
		return next, &api.MetricsForwardError{Code: api.ErrorMetricsForwardHeaderInvalid, Fallback: ce.Msg, Params: map[string]any{"name": ce.Header}}
	}
	return next, nil
}

func (m *metricsForwardService) stopStartedMetrics() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.victoria.stopMetrics(ctx); err != nil && m.log != nil {
		m.log.Warn("newly started victoria-metrics did not stop cleanly", "err", err)
	}
}

func (m *metricsForwardService) stopLocalMetrics() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.victoria.stopMetrics(ctx); err != nil && m.log != nil {
		m.log.Warn("victoria-metrics child did not stop cleanly after switching to the external endpoint", "err", err)
	}
}

// startMetricsForward wires the metrics storage setting service to the one
// metrics store (ADR 0085): the ingest pipeline already writes the store
// directly, so the service only carries the setting and the write-side
// status.
func (a *App) startMetricsForward() {
	a.metricsForward = newMetricsForward(a.cfg, a.store, a.metricsVM, a.victoria, a.log)
}
