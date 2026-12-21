package dto

// BatchFilter has the same predicates as the resource list. Fields belonging
// to another resource are refused rather than silently ignored.
type BatchFilter struct {
	Q         string `json:"q,omitempty"`
	Source    string `json:"source,omitempty"`
	Operation string `json:"operation,omitempty"`
	Presence  string `json:"presence,omitempty"`
	SourceID  string `json:"source_id,omitempty"`
	State     string `json:"state,omitempty"`
	Node      string `json:"node,omitempty"`
}

type BatchRequest struct {
	IDs      []uint       `json:"ids,omitempty"`
	Filter   *BatchFilter `json:"filter,omitempty"`
	Strategy string       `json:"strategy,omitempty"`
}

type BatchCapabilities struct {
	MaxItems               int      `json:"max_items"`
	Actions                []string `json:"actions"`
	RestartStrategies      []string `json:"restart_strategies,omitempty"`
	DefaultRestartStrategy string   `json:"default_restart_strategy,omitempty"`
}

type BatchItem struct {
	ID     uint            `json:"id"`
	Name   string          `json:"name,omitempty"`
	Status string          `json:"status"`
	Error  *ProductMessage `json:"error,omitempty"`
}

// BatchPreview resolves and checks one bounded selection without storing it.
// Clients confirm these exact IDs; execution checks each resource again.
type BatchPreview struct {
	BatchCapabilities
	Items []BatchItem `json:"items"`
}

type BatchResult struct {
	Items []BatchItem `json:"items"`
}
