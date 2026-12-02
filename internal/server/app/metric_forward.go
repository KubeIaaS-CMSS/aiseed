package app

import (
	"context"
	"errors"
	"strings"
	"sync"

	"aiseed.ai/aiseed/internal/server/api"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/metricforward"
	"aiseed.ai/aiseed/internal/server/store"
)

// metricsForwardService is api.MetricsForwardService: the metrics forward
// setting is the one source of the forwarder's configuration (ADR 0084). It
// is applied when the server starts and whenever the API saves it; nothing
// else writes it (the generic settings route refuses the key).
type metricsForwardService struct {
	store     *store.Store
	forwarder *metricforward.Forwarder
	// onSettingChanged re-points the read form's VM adapter after a save
	// (ADR 0085); nil in tests that assemble the service bare.
	onSettingChanged func()

	mu sync.Mutex // serializes updates
	// settingErr is why the stored setting could not be applied; "" when
	// it was.
	settingErr string
}

// newMetricsForward starts the forwarder for this control plane and applies
// the stored setting. A setting that does not decrypt or validate leaves
// forwarding off and is reported in the status rather than failing the
// server.
func newMetricsForward(st *store.Store, readPrivateHosts func() []string) *metricsForwardService {
	forwarder := metricforward.New(metricforward.Options{ReadPrivateHosts: readPrivateHosts})
	m := &metricsForwardService{store: st, forwarder: forwarder}
	stored, err := st.MetricsForward()
	if err == nil {
		err = forwarder.Configure(forwardConfig(stored))
	}
	if err != nil {
		m.settingErr = err.Error()
	}
	return m
}

func forwardConfig(m store.MetricsForward) metricforward.Config {
	cfg := metricforward.Config{Enabled: m.Enabled, Endpoint: m.Endpoint}
	if len(m.Headers) > 0 {
		cfg.Headers = make(map[string]string, len(m.Headers))
		for _, h := range m.Headers {
			cfg.Headers[h.Name] = h.Value
		}
	}
	return cfg
}

func (m *metricsForwardService) Forward() dto.MetricsForward {
	stored, err := m.store.MetricsForward()
	out := dto.MetricsForward{Endpoint: stored.Endpoint, Enabled: stored.Enabled, Headers: []dto.TelemetryHeaderName{}}
	for _, h := range stored.Headers {
		out.Headers = append(out.Headers, dto.TelemetryHeaderName{Name: h.Name})
	}
	st := m.forwarder.Status()
	out.Status = dto.MetricsForwardStatus{
		Active: st.Enabled, ImportURL: st.Endpoint, Forwarded: st.Forwarded, Dropped: st.Dropped, Failed: st.Failed,
		Queued: st.Queued, LastError: st.LastError, LastErrorAt: unixMS(st.LastErrorAt), LastForwardAt: unixMS(st.LastForwardAt),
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
	next, cfg, err := m.resolve(update)
	if err == nil {
		err = m.store.SetMetricsForward(next)
	}
	if err == nil {
		// Validated above, so Configure takes it.
		err = m.forwarder.Configure(cfg)
		m.settingErr = ""
	}
	m.mu.Unlock()
	if err != nil {
		return dto.MetricsForward{}, err
	}
	// The read form's VM adapter follows the same endpoint (ADR 0085): the
	// mirror writes what vm/shadow read, so both halves move together.
	m.onSettingChanged()
	return m.Forward(), nil
}

func (m *metricsForwardService) TestForward(ctx context.Context, update dto.MetricsForwardUpdate) (dto.MetricsForwardTest, error) {
	m.mu.Lock()
	_, cfg, err := m.resolve(update)
	m.mu.Unlock()
	if err != nil {
		return dto.MetricsForwardTest{}, err
	}
	res, err := m.forwarder.Test(ctx, cfg)
	out := dto.MetricsForwardTest{OK: err == nil, ImportURL: res.URL}
	if err != nil {
		out.Error = err.Error()
	}
	return out, nil
}

// resolve turns an update into the setting to store and the forwarder
// configuration it means, or a *api.MetricsForwardError. A header without a
// value takes the stored one of that name. The caller holds m.mu.
func (m *metricsForwardService) resolve(update dto.MetricsForwardUpdate) (store.MetricsForward, metricforward.Config, error) {
	next := store.MetricsForward{Enabled: update.Enabled, Endpoint: strings.TrimSpace(update.Endpoint)}
	var stored []store.TelemetryHeader
	if current, err := m.store.MetricsForward(); err == nil {
		stored = current.Headers
	}
	seen := map[string]bool{}
	for _, h := range update.Headers {
		name := strings.TrimSpace(h.Name)
		if seen[strings.ToLower(name)] {
			return next, metricforward.Config{}, &api.MetricsForwardError{Code: api.ErrorMetricsForwardHeaderInvalid, Fallback: "header " + name + " is given twice", Params: map[string]any{"name": name}}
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
			return next, metricforward.Config{}, &api.MetricsForwardError{Code: api.ErrorTelemetryHeaderValueRequired, Fallback: "header " + name + " needs a value", Params: map[string]any{"name": name}}
		}
		next.Headers = append(next.Headers, store.TelemetryHeader{Name: name, Value: value})
	}
	cfg := forwardConfig(next)
	if err := cfg.Validate(); err != nil {
		return next, metricforward.Config{}, metricsForwardConfigError(err)
	}
	return next, cfg, nil
}

func metricsForwardConfigError(err error) error {
	var ce *metricforward.ConfigError
	if !errors.As(err, &ce) {
		return err
	}
	switch ce.Field {
	case "endpoint":
		return &api.MetricsForwardError{Code: api.ErrorMetricsForwardEndpointInvalid, Fallback: ce.Msg}
	default:
		return &api.MetricsForwardError{Code: api.ErrorMetricsForwardHeaderInvalid, Fallback: ce.Msg, Params: map[string]any{"name": ce.Header}}
	}
}

// startMetricsForward mirrors every ingested metrics batch to the
// configured VictoriaMetrics (ADR 0084): the second onSamples consumer
// after the long-term statistics. Observe never blocks, so a stalled VM
// costs only the remote copy, never the local ingest.
//
// The folded batch (quantile gauges, ADR 0085) rides the same forwarder:
// the mirror must answer the series the monitor pages read, which is the
// folded shape, not the raw _bucket samples.
//
// The same setting also configures the read form's VM adapter (ADR 0085):
// vm/shadow read what the mirror writes, so one endpoint setting drives
// both halves. The shadow sampler itself starts with the other background
// workers (business_workers.go).
func (a *App) startMetricsForward(readPrivateHosts func() []string) {
	a.metricsForward = newMetricsForward(a.store, readPrivateHosts)
	a.metricsForward.onSettingChanged = a.applyMetricsReadTarget
	a.obs.OnSamples(a.metricsForward.forwarder.Observe)
	a.obs.OnQuantileSamples(a.metricsForward.forwarder.Observe)
	a.applyMetricsReadTarget()
}

// applyMetricsReadTarget points the read form's VM adapter at the endpoint
// the metrics-forward setting stores, with the same auth headers the
// forwarder sends. Called at startup and whenever the setting changes.
func (a *App) applyMetricsReadTarget() {
	if a.metricsReadForm == nil || a.metricsReadForm.reader == nil {
		return
	}
	stored, err := a.store.MetricsForward()
	if err != nil {
		a.log.Warn("metrics read form: cannot read the forward endpoint", "err", err)
		return
	}
	headers := map[string]string{}
	for _, h := range stored.Headers {
		headers[h.Name] = h.Value
	}
	if err := a.metricsReadForm.reader.Configure(stored.Endpoint, headers); err != nil {
		a.log.Warn("metrics read form: invalid endpoint", "err", err)
	}
}
