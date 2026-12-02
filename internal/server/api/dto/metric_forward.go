package dto

// MetricsForward is GET /metrics-forward: where the ingested metrics
// batches are mirrored (store.MetricsForward, ADR 0084) and what the
// forwarding did since the server started. Header values are secrets and
// never come back; a header is listed by name only.
type MetricsForward struct {
	Enabled  bool                  `json:"enabled"`
	// Endpoint is the VictoriaMetrics address as entered.
	Endpoint string                `json:"endpoint"`
	Headers  []TelemetryHeaderName `json:"headers"`
	Status   MetricsForwardStatus  `json:"status"`
}

// MetricsForwardStatus is the running forwarding.
type MetricsForwardStatus struct {
	// Active says batches are being sent; ImportURL is where.
	Active    bool   `json:"active"`
	ImportURL string `json:"import_url"`
	// Forwarded counts samples VM accepted since the server started;
	// Dropped those lost before sending (the queue was full); Failed
	// those VM refused or that could not be delivered.
	Forwarded uint64 `json:"forwarded"`
	Dropped   uint64 `json:"dropped"`
	Failed    uint64 `json:"failed"`
	Queued    int    `json:"queued"`
	// LastError is the latest failure, with its time (Unix milliseconds);
	// LastForwardAt the latest accepted batch. Null when none yet.
	LastError     string `json:"last_error"`
	LastErrorAt   *int64 `json:"last_error_at"`
	LastForwardAt *int64 `json:"last_forward_at"`
	// SettingError says why a stored setting could not be applied (it does
	// not decrypt); empty when it applies.
	SettingError string `json:"setting_error"`
}

// MetricsForwardUpdate is the body of PUT /metrics-forward and POST
// /metrics-forward/test: the whole setting. A header given without a value
// keeps the value stored under its name; a stored header left out is
// removed.
type MetricsForwardUpdate struct {
	Enabled  bool                    `json:"enabled"`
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
