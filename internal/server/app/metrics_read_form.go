package app

import (
	"strings"

	"aiseed.ai/aiseed/internal/server/tsdb"
	"aiseed.ai/aiseed/internal/server/tsdbvm"
)

// metricsReadSource is app.Config.MetricsReadSource validated at assembly:
// "" and "sqlite" are the embedded store, "vm" reads VictoriaMetrics,
// "shadow" reads SQLite and compares against VictoriaMetrics (ADR 0085).
// Anything else fails the start rather than silently reading the default.
type metricsReadSource string

const (
	readSourceSQLite metricsReadSource = ""       // zero value: the embedded metrics.db
	readSourceVM     metricsReadSource = "vm"     // read VM, write SQLite
	readSourceShadow metricsReadSource = "shadow" // read SQLite, compare VM
)

func parseMetricsReadSource(v string) (metricsReadSource, bool) {
	switch metricsReadSource(strings.TrimSpace(strings.ToLower(v))) {
	case "", "sqlite":
		return readSourceSQLite, true
	case "vm":
		return readSourceVM, true
	case "shadow":
		return readSourceShadow, true
	default:
		return "", false
	}
}

// metricsReadForm is the assembled read path: the Store every monitor read
// takes, plus the pieces only some forms run.
type metricsReadForm struct {
	// store answers QueryRange/QueryLatest for the monitor read path.
	// Always non-nil: the zero form passes the pipeline's own TSDB through.
	store tsdb.Store
	// reader is the VM adapter; nil in the zero (sqlite) form.
	reader *tsdbvm.Reader
	// shadow, when set, runs the compare loop until Close.
	shadow *shadowCompare
}

// assembleMetricsReadForm resolves the deployment form's read path. It never
// blocks on VM: the reader's endpoint is configured later (applyMetricsReadTarget)
// from the same setting the forwarder reads, so a server without the setting
// starts in every form and vm/shadow answer ErrNotConfigured until it is set.
func assembleMetricsReadForm(cfg Config, obs *observability, readPrivateHosts func() []string) (*metricsReadForm, error) {
	src, ok := parseMetricsReadSource(cfg.MetricsReadSource)
	if !ok {
		return nil, &invalidMetricsReadSourceError{value: cfg.MetricsReadSource}
	}
	embedded := obs.TSDB()
	form := &metricsReadForm{store: embedded}
	switch src {
	case readSourceSQLite:
		return form, nil
	case readSourceVM:
		form.reader = tsdbvm.New(tsdbvm.Options{ReadPrivateHosts: readPrivateHosts})
		form.store = tsdbvm.NewCombined(embedded, form.reader)
		return form, nil
	case readSourceShadow:
		form.reader = tsdbvm.New(tsdbvm.Options{ReadPrivateHosts: readPrivateHosts})
		form.shadow = newShadowCompare(embedded, form.reader)
		return form, nil
	}
	return form, nil
}

type invalidMetricsReadSourceError struct{ value string }

func (e *invalidMetricsReadSourceError) Error() string {
	return "metrics_read_source: want sqlite, vm or shadow, got " + e.value
}

// metricsReadStore is the tsdb.Store the monitor read path answers from:
// the form's store, or the embedded one when no form was assembled (tests).
func (a *App) metricsReadStore() tsdb.Store {
	if a.metricsReadForm == nil || a.metricsReadForm.store == nil {
		if a.obs == nil {
			return nil
		}
		return a.obs.TSDB()
	}
	return a.metricsReadForm.store
}

// metricsReadSourceValue reports the running form for the UI badge: the
// configured value even when no reader is attached ("sqlite").
func (a *App) metricsReadSourceValue() metricsReadSource {
	if a.metricsReadForm == nil {
		return readSourceSQLite
	}
	if a.metricsReadForm.reader == nil {
		return readSourceSQLite
	}
	if a.metricsReadForm.shadow != nil {
		return readSourceShadow
	}
	return readSourceVM
}
