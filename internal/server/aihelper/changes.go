package aihelper

import (
	"aiseed.ai/aiseed/internal/server/messages"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ChangeMode is authorization supplied by the caller, never by a model tool.
type ChangeMode string

const (
	ChangeReadOnly       ChangeMode = "read_only"
	ChangeConfirm        ChangeMode = "confirm"
	ChangeAutoReversible ChangeMode = "auto_reversible"
	ChangeAutoAll        ChangeMode = "auto_all"
	MaxChangeActions                = 5
)

func ValidChangeMode(mode ChangeMode) bool {
	return mode == "" || mode == ChangeReadOnly || mode == ChangeConfirm || mode == ChangeAutoReversible || mode == ChangeAutoAll
}

// ChangeAction is the exact request proposed by the model. Pattern and impact
// are resolved by the server; caller-supplied values are rejected by the tool.
type ChangeAction struct {
	Method  string          `json:"method"`
	Path    string          `json:"path"`
	Body    json.RawMessage `json:"body,omitempty"`
	Reason  string          `json:"reason"`
	Pattern string          `json:"pattern"`
	Impact  Impact          `json:"impact"`
}
type ChangeResult struct {
	Status     string          `json:"status"`
	HTTPStatus int             `json:"http_status,omitempty"`
	Body       json.RawMessage `json:"body,omitempty"`
}
type ChangeCard struct {
	ID        string         `json:"id,omitempty"`
	Status    string         `json:"status"`
	ExpiresAt time.Time      `json:"expires_at"`
	Actions   []ChangeAction `json:"actions"`
	Results   []ChangeResult `json:"results,omitempty"`
}

// ChangeExecutor resolves and invokes existing business HTTP handlers using
// the current caller's credentials. It cannot access the database or SSH.
type ChangeExecutor interface {
	ResolveChange(method, path string) (string, Impact)
	ExecuteChange(context.Context, ChangeAction) (int, json.RawMessage, error)
}

var ErrChangeUnavailable = messages.NewProductError(messages.ErrorAIChangeUnavailable, "assistant action unavailable, expired or already consumed", nil)
var ErrChangeDenied = messages.NewProductError(messages.ErrorAIChangeDenied, "assistant action is not allowed", nil)

type pendingChange struct {
	owner string
	card  ChangeCard
}

// PendingChanges owns ephemeral approvals. Nothing survives a server restart.
// Entries are bounded and expired on access; consuming precedes any I/O, so
// errors and lost responses never create a replayable approval.
type PendingChanges struct {
	mu      sync.Mutex
	entries map[string]pendingChange
}

func (p *PendingChanges) put(owner string, card ChangeCard) (ChangeCard, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now().UTC()
	for id, e := range p.entries {
		if !now.Before(e.card.ExpiresAt) {
			delete(p.entries, id)
		}
	}
	if len(p.entries) >= 1024 {
		return ChangeCard{}, ErrChangeUnavailable
	}
	var id [24]byte
	if _, err := rand.Read(id[:]); err != nil {
		return ChangeCard{}, err
	}
	card.ID = hex.EncodeToString(id[:])
	card.ExpiresAt = now.Add(5 * time.Minute)
	if p.entries == nil {
		p.entries = map[string]pendingChange{}
	}
	p.entries[card.ID] = pendingChange{owner: owner, card: cloneChangeCard(card)}
	return card, nil
}
func (p *PendingChanges) Take(id, owner string, now time.Time) (ChangeCard, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.entries[id]
	if !ok || entry.owner != owner {
		return ChangeCard{}, ErrChangeUnavailable
	}
	delete(p.entries, id)
	if !now.Before(entry.card.ExpiresAt) {
		return ChangeCard{}, ErrChangeUnavailable
	}
	return entry.card, nil
}

// ChangeSession owns one ask's action budget, ordered execution, cards and
// failure boundary. Concurrent model calls cannot bypass that boundary.
type ChangeSession struct {
	mu       sync.Mutex
	mode     ChangeMode
	owner    string
	pending  *PendingChanges
	executor ChangeExecutor
	used     int
	stopped  bool
	cards    []ChangeCard
}

func NewChangeSession(mode ChangeMode, owner string, pending *PendingChanges, executor ChangeExecutor) *ChangeSession {
	return &ChangeSession{mode: mode, owner: owner, pending: pending, executor: executor}
}
func (s *ChangeSession) Cards() []ChangeCard {
	s.mu.Lock()
	defer s.mu.Unlock()
	cards := make([]ChangeCard, len(s.cards))
	for i, card := range s.cards {
		cards[i] = cloneChangeCard(card)
	}
	return cards
}
func (s *ChangeSession) Change(ctx context.Context, actions []ChangeAction) (ChangeCard, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cards) > 0 && s.cards[len(s.cards)-1].Status == "pending" {
		return ChangeCard{}, ErrChangeDenied
	}
	if s.stopped || len(actions) == 0 || s.used+len(actions) > MaxChangeActions || !ValidChangeMode(s.mode) {
		return ChangeCard{}, ErrChangeDenied
	}
	actions = append([]ChangeAction(nil), actions...)
	confirm := false
	for i := range actions {
		a := &actions[i]
		if !validChangeRequest(*a) {
			return ChangeCard{}, ErrChangeDenied
		}
		a.Pattern, a.Impact = s.executor.ResolveChange(a.Method, a.Path)
		if a.Pattern == "" || a.Impact == "" || a.Impact == Forbidden {
			return ChangeCard{}, ErrChangeDenied
		}
		if a.Impact != Read {
			if s.mode == "" || s.mode == ChangeReadOnly {
				return ChangeCard{}, ErrChangeDenied
			}
			confirm = confirm || s.mode == ChangeConfirm || s.mode == ChangeAutoReversible && a.Impact == Irreversible
		}
	}
	s.used += len(actions)
	card := ChangeCard{Status: "pending", Actions: actions}
	if confirm {
		var err error
		card, err = s.pending.put(s.owner, card)
		if err != nil {
			return ChangeCard{}, err
		}
	} else {
		card = s.execute(ctx, actions)
	}
	s.cards = append(s.cards, cloneChangeCard(card))
	return card, nil
}
func (s *ChangeSession) Execute(ctx context.Context, actions []ChangeAction) ChangeCard {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.execute(ctx, actions)
}
func (s *ChangeSession) execute(ctx context.Context, actions []ChangeAction) ChangeCard {
	card := ChangeCard{Status: "done", Actions: actions, Results: make([]ChangeResult, len(actions))}
	for i, a := range actions {
		if s.stopped {
			card.Results[i].Status = "skipped"
			continue
		}
		pattern, impact := s.executor.ResolveChange(a.Method, a.Path)
		if pattern != a.Pattern || impact != a.Impact || impact == Forbidden || impact == "" {
			card.Results[i].Status = "failed"
			s.stopped = true
			card.Status = "failed"
			continue
		}
		status, body, err := s.executor.ExecuteChange(ctx, a)
		result := ChangeResult{Status: "done", HTTPStatus: status, Body: RedactChangeBody(body)}
		if err != nil {
			result.Status = "unknown"
			result.Body = nil
		} else if status < 200 || status >= 300 {
			result.Status = "failed"
		}
		card.Results[i] = result
		if result.Status != "done" {
			s.stopped = true
			card.Status = result.Status
		}
	}
	return card
}
func validChangeRequest(a ChangeAction) bool {
	if a.Method != "POST" && a.Method != "PUT" && a.Method != "PATCH" && a.Method != "DELETE" {
		return false
	}
	u, err := url.Parse(a.Path)
	if err != nil || u.IsAbs() || u.Host != "" || u.Fragment != "" || !strings.HasPrefix(a.Path, "/") || strings.HasPrefix(a.Path, "//") || strings.Contains(a.Path, "..") || strings.Contains(a.Path, "%") || len(a.Path) > 2048 || len(a.Reason) == 0 || len(a.Reason) > 1000 || len(a.Body) > 64<<10 {
		return false
	}
	if u.RawQuery != "" {
		query, err := url.ParseQuery(u.RawQuery)
		if err != nil || a.Method != "PUT" || len(query) != 1 || len(query["dry_run"]) != 1 || query.Get("dry_run") != "1" {
			return false
		}
	}
	if len(a.Body) > 0 {
		var value any
		if json.Unmarshal(a.Body, &value) != nil || containsSecret(value) {
			return false
		}
	}
	return true
}
func secretChangeKey(key string) bool {
	key = strings.ToLower(key)
	return strings.Contains(key, "password") || strings.Contains(key, "secret") || strings.Contains(key, "token") || strings.Contains(key, "credential") || strings.Contains(key, "api_key") || key == "authorization" || key == "env" || key == "envs" || key == "environment" || key == "headers"
}
func containsSecret(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		if name, ok := pairName(v); ok && sensitiveKey.MatchString(name) {
			return true
		}
		for k, x := range v {
			if secretChangeKey(k) || containsSecret(x) {
				return true
			}
		}
	case string:
		return redactString(v) != v || sensitiveFlag.MatchString(v)
	case []any:
		for _, x := range v {
			if containsSecret(x) {
				return true
			}
		}
	}
	return false
}

// RedactChangeBody strips credential fields from successful API responses.
// Error bodies are suppressed by the adapter; business errors can echo input.
func RedactChangeBody(body json.RawMessage) json.RawMessage {
	var value any
	if json.Unmarshal(body, &value) != nil {
		return nil
	}
	var scrub func(any)
	scrub = func(value any) {
		switch v := value.(type) {
		case map[string]any:
			for k, x := range v {
				if secretChangeKey(k) {
					v[k] = "[redacted]"
				} else {
					scrub(x)
				}
			}
		case []any:
			for _, x := range v {
				scrub(x)
			}
		}
	}
	scrub(value)
	out, _ := json.Marshal(redact(value))
	return out
}

func cloneChangeCard(card ChangeCard) ChangeCard {
	card.Actions = append([]ChangeAction(nil), card.Actions...)
	for i := range card.Actions {
		card.Actions[i].Body = append(json.RawMessage(nil), card.Actions[i].Body...)
	}
	card.Results = append([]ChangeResult(nil), card.Results...)
	for i := range card.Results {
		card.Results[i].Body = append(json.RawMessage(nil), card.Results[i].Body...)
	}
	return card
}
