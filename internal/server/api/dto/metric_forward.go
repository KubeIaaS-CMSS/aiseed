package dto

// MetricsForward is GET /metrics-forward: the metrics storage setting
// (store.MetricsForward, ADR 0085) and what the metrics store's write side
// did since the server started. VictoriaMetrics is the only metrics store,
// so there is no enabled switch — endpoint and auth headers are the whole
// setting. Header values are secrets and never come back; a header is
// listed by name only.
type MetricsForward struct {
	// Endpoint is the VictoriaMetrics address as entered.
	Endpoint string                `json:"endpoint"`
	Headers  []TelemetryHeaderName `json:"headers"`
	Status   MetricsForwardStatus  `json:"status"`
}

// MetricsForwardStatus is the metrics store's write side since start.
type MetricsForwardStatus struct {
	// ImportURL is where batches are posted.
	ImportURL string `json:"import_url"`
	// Forwarded counts samples VM accepted directly; Spooled those parked
	// on disk after retries ran out; Replayed those the spool delivered
	// later; SpoolDropped those lost because the spool was full; Dropped
	// those lost outright (permanent refusal, or no spool).
	Forwarded    uint64 `json:"forwarded"`
	Spooled      uint64 `json:"spooled"`
	Replayed     uint64 `json:"replayed"`
	SpoolDropped uint64 `json:"spool_dropped"`
	Dropped      uint64 `json:"dropped"`
	// Degraded says unwritten data is waiting in the spool: writes are
	// reaching VM later than the monitor pages expect.
	Degraded bool `json:"degraded"`
	// SettingError says why a stored setting could not be applied (it does
	// not decrypt); empty when it applies.
	SettingError string `json:"setting_error"`
}

// MetricsForwardUpdate is the body of PUT /metrics-forward and POST
// /metrics-forward/test: the whole setting. A header given without a value
// keeps the value stored under its name; a stored header left out is
// removed.
type MetricsForwardUpdate struct {
	Endpoint string                  `json:"endpoint"`
	Headers  []TelemetryHeaderUpdate `json:"headers"`
}

// MetricsForwardTest is POST /metrics-forward/test: whether VM accepted
// one test line sent with the draft setting.
type MetricsForwardTest struct {
	OK bool `json:"ok"`
	// ImportURL is where the line was posted.
	ImportURL string `json:"import_url"`
	// Error is why it was not accepted; empty when it was.
	Error string `json:"error"`
}
