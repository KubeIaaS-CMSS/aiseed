package dto

import "time"

// AIChangeCard carries an exact JSON request as text, rather than an opaque
// response schema that varies with the target business route.
type AIChangeCard struct {
	ID        string           `json:"id,omitempty"`
	Status    string           `json:"status"`
	ExpiresAt time.Time        `json:"expires_at"`
	Actions   []AIChangeAction `json:"actions"`
	Results   []AIChangeResult `json:"results,omitempty"`
}
type AIChangeAction struct {
	Method   string `json:"method"`
	Path     string `json:"path"`
	BodyJSON string `json:"body_json,omitempty"`
	Reason   string `json:"reason"`
	Pattern  string `json:"pattern"`
	Impact   string `json:"impact"`
}
type AIChangeResult struct {
	Status     string `json:"status"`
	HTTPStatus int    `json:"http_status,omitempty"`
	BodyJSON   string `json:"body_json,omitempty"`
}

type AIStreamChanges struct {
	Cards []AIChangeCard `json:"cards"`
}

// AIChangeFailure preserves action outcomes if the answer fails afterwards.
type AIChangeFailure struct {
	Code    string         `json:"code"`
	Error   string         `json:"error"`
	Changes []AIChangeCard `json:"changes"`
}
