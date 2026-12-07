package app

import (
	"context"
	"errors"
	"strings"
	"sync"

	"aiseed.ai/aiseed/internal/server/api"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/tsdbvm"
)

// metricsForwardService is api.MetricsForwardService: the metrics storage
// setting is the one source of the tsdbvm store's configuration (ADR 0085).
// There is no enabled switch — VictoriaMetrics is the only metrics store, so
// the setting is the endpoint and auth headers alone. It is applied when the
// server starts and whenever the API saves it; nothing else writes it (the
// generic settings route refuses the key).
type metricsForwardService struct {
	store *store.Store
	vm    *tsdbvm.Store

	mu sync.Mutex // serializes updates
	// settingErr is why the stored setting could not be applied; "" when
	// it was.
	settingErr string
}

// newMetricsForward applies the stored metrics storage setting to the
// tsdbvm store. A setting that does not decrypt or validate leaves the store
// on its startup configuration and is reported in the status rather than
// failing the server.
func newMetricsForward(st *store.Store, vm *tsdbvm.Store) *metricsForwardService {
	m := &metricsForwardService{store: st, vm: vm}
	stored, err := st.MetricsForward()
	if err == nil && stored.Endpoint != "" {
		err = vm.Configure(stored.Endpoint, forwardHeaders(stored.Headers))
	}
	if err != nil {
		m.settingErr = err.Error()
	}
	return m
}

// endpointMode is how a store endpoint was resolved (ADR 0087).
type endpointMode string

const (
	endpointModeStored endpointMode = "stored" // saved setting (external)
	endpointModeConfig endpointMode = "config" // server.yaml (external)
	endpointModeLocal  endpointMode = "local"  // no external endpoint → start a child process
	endpointModeUnset  endpointMode = "unset"  // neither external nor a binary found
)

// resolveMetricsEndpointMode is the two-phase resolver (ADR 0087 decision 1).
// Phase A (this function) is pure: it reads config and returns the endpoint,
// headers and mode without side effects. Phase B (startVictoriaProcesses)
// runs only when mode is local/unset.
func resolveMetricsEndpointMode(cfg *Config, st *store.Store) (string, map[string]string, endpointMode) {
	stored, err := st.MetricsForward()
	if err == nil && stored.Endpoint != "" {
		return stored.Endpoint, forwardHeaders(stored.Headers), endpointModeStored
	}
	if cfg.MetricsVictoriaMetricsURL != "" {
		return cfg.MetricsVictoriaMetricsURL, cfg.MetricsVictoriaMetricsHeaders, endpointModeConfig
	}
	return "", nil, endpointModeLocal
}

// resolveMetricsEndpoint picks the metrics store's startup configuration
// (ADR 0085): the stored metrics storage setting wins when it carries an
// endpoint, server.yaml's metrics_victoriametrics_url is the deployment
// default. Both unset falls back to a local child process (ADR 0087); if
// no binary is available either, the start fails.
func resolveMetricsEndpoint(cfg *Config, st *store.Store) (string, map[string]string, error) {
	ep, headers, mode := resolveMetricsEndpointMode(cfg, st)
	if mode == endpointModeLocal {
		// Phase B runs in startVictoriaProcesses before this is called for
		// the local case. If we reach here with mode local and no endpoint,
		// the binary was missing.
		bin := binaryPath(cfg.DataDir, "victoria-metrics")
		if bin == "" {
			return "", nil, errors.New("metrics_victoriametrics_url: the metrics store endpoint is not configured — VictoriaMetrics is the only metrics store (ADR 0085); set metrics_victoriametrics_url in server.yaml (e.g. http://127.0.0.1:8428) or save the Metrics storage setting, or install the bundled binary in <data_dir>/victoria-bin/")
		}
		// The caller (assembleBusiness) handles local startup before this
		// resolver is reached; reaching here means the manager already ran.
		return "", nil, nil
	}
	if ep == "" {
		return "", nil, errors.New("metrics_victoriametrics_url: the metrics store endpoint is not configured — VictoriaMetrics is the only metrics store (ADR 0085); set metrics_victoriametrics_url in server.yaml (e.g. http://127.0.0.1:8428) or save the Metrics storage setting")
	}
	return ep, headers, nil
}

func forwardHeaders(headers []store.TelemetryHeader) map[string]string {
	out := make(map[string]string, len(headers))
	for _, h := range headers {
		out[h.Name] = h.Value
	}
	return out
}

func (m *metricsForwardService) Forward() dto.MetricsForward {
	stored, err := m.store.MetricsForward()
	out := dto.MetricsForward{Endpoint: stored.Endpoint, Headers: []dto.TelemetryHeaderName{}}
	for _, h := range stored.Headers {
		out.Headers = append(out.Headers, dto.TelemetryHeaderName{Name: h.Name})
	}
	st := m.vm.WriteStats()
	out.Status = dto.MetricsForwardStatus{
		Forwarded: st.Forwarded, Spooled: st.Spooled, Replayed: st.Replayed,
		SpoolDropped: st.SpoolDropped, Dropped: st.Dropped,
		Degraded: st.Degraded,
	}
	if u, err := tsdbvm.ImportURL(stored.Endpoint); err == nil {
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

func (m *metricsForwardService) UpdateForward(update dto.MetricsForwardUpdate) (dto.MetricsForward, error) {
	m.mu.Lock()
	next, err := m.resolve(update)
	if err == nil {
		err = m.store.SetMetricsForward(next)
	}
	if err == nil {
		// Validated above, so Configure takes it.
		err = m.vm.Configure(next.Endpoint, forwardHeaders(next.Headers))
		m.settingErr = ""
	}
	m.mu.Unlock()
	if err != nil {
		return dto.MetricsForward{}, err
	}
	return m.Forward(), nil
}

func (m *metricsForwardService) TestForward(ctx context.Context, update dto.MetricsForwardUpdate) (dto.MetricsForwardTest, error) {
	m.mu.Lock()
	next, err := m.resolve(update)
	m.mu.Unlock()
	if err != nil {
		return dto.MetricsForwardTest{}, err
	}
	res := m.vm.Test(ctx, next.Endpoint, forwardHeaders(next.Headers))
	u, _ := tsdbvm.ImportURL(next.Endpoint)
	out := dto.MetricsForwardTest{OK: res == nil, ImportURL: u}
	if res != nil {
		out.Error = res.Error()
	}
	return out, nil
}

// resolve turns an update into the setting to store, or a
// *api.MetricsForwardError. A header without a value takes the stored one of
// that name. The caller holds m.mu.
func (m *metricsForwardService) resolve(update dto.MetricsForwardUpdate) (store.MetricsForward, error) {
	next := store.MetricsForward{Endpoint: strings.TrimSpace(update.Endpoint)}
	var stored []store.TelemetryHeader
	if current, err := m.store.MetricsForward(); err == nil {
		stored = current.Headers
	}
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
			for _, s := range stored {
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

// startMetricsForward wires the metrics storage setting service to the one
// metrics store (ADR 0085): the ingest pipeline already writes the store
// directly, so the service only carries the setting and the write-side
// status.
func (a *App) startMetricsForward() {
	a.metricsForward = newMetricsForward(a.store, a.metricsVM)
}
