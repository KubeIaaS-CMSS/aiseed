package app

import (
	"context"
	"errors"
	"strings"
	"sync"

	"aiseed.ai/aiseed/internal/server/api"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/logsvl"
	"aiseed.ai/aiseed/internal/server/store"
)

// logsStorageService is api.LogsStorageService: the log storage setting is
// the one source of the logsvl store's configuration (ADR 0086). There is
// no enabled switch — VictoriaLogs is the only log store, so the setting is
// the endpoint and auth headers alone. It is applied when the server starts
// and whenever the API saves it; nothing else writes it (the generic
// settings route refuses the key).
type logsStorageService struct {
	store *store.Store
	vl    *logsvl.Reader

	mu sync.Mutex // serializes updates
	// settingErr is why the stored setting could not be applied; "" when
	// it was.
	settingErr string
}

// newLogsStorage applies the stored log storage setting to the logsvl
// reader. A setting that does not decrypt or validate leaves the reader on
// its startup configuration and is reported in the status rather than
// failing the server.
func newLogsStorage(st *store.Store, vl *logsvl.Reader) *logsStorageService {
	m := &logsStorageService{store: st, vl: vl}
	stored, err := st.LogsStorage()
	if err == nil && stored.Endpoint != "" {
		err = vl.Configure(stored.Endpoint, forwardHeaders(stored.Headers))
	}
	if err != nil {
		m.settingErr = err.Error()
	}
	return m
}

// resolveLogsEndpointMode is the two-phase resolver for the log store
// (ADR 0087 decision 1). See resolveMetricsEndpointMode for the modes.
func resolveLogsEndpointMode(cfg *Config, st *store.Store) (string, map[string]string, endpointMode) {
	stored, err := st.LogsStorage()
	if err == nil && stored.Endpoint != "" {
		return stored.Endpoint, forwardHeaders(stored.Headers), endpointModeStored
	}
	if cfg.LogsVictoriaLogsURL != "" {
		return cfg.LogsVictoriaLogsURL, cfg.LogsVictoriaLogsHeaders, endpointModeConfig
	}
	return "", nil, endpointModeLocal
}

// resolveLogsEndpoint picks the log store's startup configuration (ADR
// 0086): the stored log storage setting wins when it carries an endpoint,
// server.yaml's logs_victorialogs_url is the deployment default. Both
// unset falls back to a local child process (ADR 0087); if no binary is
// available either, the start fails.
func resolveLogsEndpoint(cfg *Config, st *store.Store) (string, map[string]string, error) {
	ep, headers, mode := resolveLogsEndpointMode(cfg, st)
	if mode == endpointModeLocal {
		bin := binaryPath(cfg.DataDir, "victoria-logs")
		if bin == "" {
			return "", nil, errors.New("logs_victorialogs_url: the log store endpoint is not configured — VictoriaLogs is the only log store (ADR 0086); set logs_victorialogs_url in server.yaml (e.g. http://127.0.0.1:9428) or save the Log storage setting, or install the bundled binary in <data_dir>/victoria-bin/")
		}
		return "", nil, nil
	}
	if ep == "" {
		return "", nil, errors.New("logs_victorialogs_url: the log store endpoint is not configured — VictoriaLogs is the only log store (ADR 0086); set logs_victorialogs_url in server.yaml (e.g. http://127.0.0.1:9428) or save the Log storage setting")
	}
	return ep, headers, nil
}

func (m *logsStorageService) Forward() dto.LogsStorage {
	stored, err := m.store.LogsStorage()
	out := dto.LogsStorage{Endpoint: stored.Endpoint, Headers: []dto.TelemetryHeaderName{}}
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
	if u, e := logsvl.InsertURL(stored.Endpoint); e == nil {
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

func (m *logsStorageService) UpdateForward(update dto.LogsStorageUpdate) (dto.LogsStorage, error) {
	m.mu.Lock()
	next, err := m.resolve(update)
	if err == nil {
		err = m.store.SetLogsStorage(next)
	}
	if err == nil {
		// Validated above, so Configure takes it. Configure also wakes
		// the spool's replay loop, so a repaired endpoint drains parked
		// batches at once.
		err = m.vl.Configure(next.Endpoint, forwardHeaders(next.Headers))
		m.settingErr = ""
	}
	m.mu.Unlock()
	if err != nil {
		return dto.LogsStorage{}, err
	}
	return m.Forward(), nil
}

func (m *logsStorageService) TestForward(ctx context.Context, update dto.LogsStorageUpdate) (dto.LogsStorageTest, error) {
	m.mu.Lock()
	next, err := m.resolve(update)
	m.mu.Unlock()
	if err != nil {
		return dto.LogsStorageTest{}, err
	}
	res := m.vl.Test(ctx, next.Endpoint, forwardHeaders(next.Headers))
	u, _ := logsvl.InsertURL(next.Endpoint)
	out := dto.LogsStorageTest{OK: res == nil, InsertURL: u}
	if res != nil {
		out.Error = res.Error()
	}
	return out, nil
}

// resolve turns an update into the setting to store, or a
// *api.LogsStorageError. A header without a value takes the stored one of
// that name. The caller holds m.mu.
func (m *logsStorageService) resolve(update dto.LogsStorageUpdate) (store.LogsStorage, error) {
	next := store.LogsStorage{Endpoint: strings.TrimSpace(update.Endpoint)}
	var stored []store.TelemetryHeader
	if current, err := m.store.LogsStorage(); err == nil {
		stored = current.Headers
	}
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
			for _, s := range stored {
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

// startLogsStorage wires the log storage setting service to the one log
// store (ADR 0086): the ingest pipeline already writes the store directly,
// so the service only carries the setting and the write-side status.
func (a *App) startLogsStorage() {
	a.logsStorage = newLogsStorage(a.store, a.logsVL)
}
