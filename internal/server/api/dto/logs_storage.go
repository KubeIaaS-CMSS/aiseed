package dto

// LogsStorage is GET /logs-storage: the effective log storage source
// (store.LogsStorage or server.yaml, ADR 0086) and what the log store's
// write side did since the server started. Header values are secrets and
// never come back; a header is listed by name only.
type LogsStorage struct {
	// Mode is the effective source: "local" (bundled child process),
	// "external" (saved endpoint), or "config" (server.yaml).
	Mode string `json:"mode"`
	// Endpoint is the external base address. In config mode it is inherited
	// from server.yaml; local mode never exposes the child's loopback URL.
	Endpoint string                `json:"endpoint"`
	Headers  []TelemetryHeaderName `json:"headers"`
	Status   LogsStorageStatus     `json:"status"`
}

// LogsStorageStatus is the log store's write side since start.
type LogsStorageStatus struct {
	// InsertURL is where batches are posted.
	InsertURL string `json:"insert_url"`
	// Appended counts lines VictoriaLogs accepted directly; Spooled those
	// parked on disk after retries ran out; Replayed those the spool
	// delivered later; SpoolDropped those lost because the spool was
	// full; Dropped those lost outright (permanent refusal, or no spool).
	Appended     uint64 `json:"appended"`
	Spooled      uint64 `json:"spooled"`
	Replayed     uint64 `json:"replayed"`
	SpoolDropped uint64 `json:"spool_dropped"`
	Dropped      uint64 `json:"dropped"`
	// SpoolBytes/SpoolFiles are the undelivered backlog on disk.
	SpoolBytes int64 `json:"spool_bytes"`
	SpoolFiles int64 `json:"spool_files"`
	// Degraded says unwritten data is waiting in the spool: writes are
	// reaching VictoriaLogs later than the logs pages expect.
	Degraded bool `json:"degraded"`
	// SettingError says why a stored setting could not be applied (it does
	// not decrypt); empty when it applies.
	SettingError string `json:"setting_error"`
}

// LogsStorageUpdate is the body of PUT /logs-storage and POST
// /logs-storage/test: the whole setting. A header given without a value
// keeps the value stored under its name; a stored header left out is
// removed.
type LogsStorageUpdate struct {
	// Mode is absent for legacy clients. Explicit values are "local" and
	// "external"; absent keeps the endpoint-only semantics.
	Mode     *string                 `json:"mode,omitempty"`
	Endpoint string                  `json:"endpoint"`
	Headers  []TelemetryHeaderUpdate `json:"headers"`
}

// LogsStorageTest is POST /logs-storage/test: whether VictoriaLogs accepted
// one test line sent with the draft setting.
type LogsStorageTest struct {
	OK bool `json:"ok"`
	// InsertURL is where the line was posted.
	InsertURL string `json:"insert_url"`
	// Error is why it was not accepted; empty when it was.
	Error string `json:"error"`
}
