package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/server/aihelper"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/messages"

	"aiseed.ai/aiseed/internal/server/store"
)

// aiChangeReader carries the action budget for one ask while preserving the
// existing read adapter. Approval state belongs to the server's bounded owner.
type aiChangeReader struct {
	*aiReader
	session *aihelper.ChangeSession
}

func (rd *aiChangeReader) Change(ctx context.Context, actions []aihelper.ChangeAction) (aihelper.ChangeCard, error) {
	return rd.session.Change(ctx, actions)
}
func (rd *aiChangeReader) ChangeCards() []aihelper.ChangeCard { return rd.session.Cards() }
func (rd *aiReader) ResolveChange(method, path string) (string, aihelper.Impact) {
	if rd.mux == nil {
		return "", ""
	}
	u, err := url.Parse(path)
	if err != nil {
		return "", ""
	}
	pattern := rd.mux.Find(chi.NewRouteContext(), method, u.Path)
	return pattern, aihelper.ClassifyRequest(method, pattern, u.RawQuery)
}
func (rd *aiReader) ExecuteChange(ctx context.Context, action aihelper.ChangeAction) (int, json.RawMessage, error) {
	// Reset routing and cached identity: the existing middleware revalidates the
	// forwarded credential and the business handler checks the current object.
	ctx = context.WithValue(ctx, chi.RouteCtxKey, (*chi.Context)(nil))
	ctx = context.WithValue(ctx, identityKey{}, identity{})
	ctx = context.WithValue(ctx, assistantReadKey{}, true)
	req, err := http.NewRequestWithContext(ctx, action.Method, action.Path, bytes.NewReader(action.Body))
	if err != nil {
		return 0, nil, err
	}
	req.Header = rd.header.Clone()
	if req.Header == nil {
		req.Header = http.Header{}
	}
	req.Header.Set("Content-Type", "application/json")
	for _, cookie := range rd.cookies {
		req.AddCookie(cookie)
	}
	response := &capturedResponse{header: http.Header{}, status: http.StatusOK}
	rd.mux.ServeHTTP(response, req)
	if rd.log != nil {
		rd.log.Info("ai api action", slog.String("user", rd.user), slog.String("method", action.Method), slog.String("route", action.Pattern), slog.String("impact", string(action.Impact)), slog.Int("status", response.status), slog.Int("request_bytes", len(action.Body)), slog.Bool("unknown", response.over))
	}
	if response.over {
		return response.status, nil, errAIReadTooLarge
	}
	// Error messages from business handlers may echo user input. Status is the
	// safe result; do not pass arbitrary errors back to the model or audit log.
	if response.status >= 400 {
		return response.status, nil, nil
	}
	return response.status, response.body.Bytes(), nil
}
func (a *apiHandlers) changeReaderFor(r *http.Request, mode aihelper.ChangeMode) *aiChangeReader {
	reader := a.apiReaderFor(r).(*aiReader)
	owner := ""
	if id, err := a.authenticateIdentity(r); err == nil {
		owner = changeOwner(id)
	}
	return &aiChangeReader{aiReader: reader, session: aihelper.NewChangeSession(mode, owner, &a.aiChanges, reader)}
}
func changeOwner(id identity) string {
	if id.token != nil {
		return fmt.Sprintf("token:%d:tenant:%d:membership:%d:%d", id.claims.UserID, id.claims.TenantID, id.claims.MembershipVersion, id.token.ID)
	}
	return fmt.Sprintf("session:%d:tenant:%d:membership:%d:%s", id.claims.UserID, id.claims.TenantID, id.claims.MembershipVersion, id.claims.SessionID)
}
func changeCards(api aihelper.APIReader) []dto.AIChangeCard {
	if reader, ok := api.(interface{ ChangeCards() []aihelper.ChangeCard }); ok {
		cards := reader.ChangeCards()
		out := make([]dto.AIChangeCard, len(cards))
		for i, card := range cards {
			out[i] = changeCardDTO(card)
		}
		return out
	}
	return nil
}
func changeCardDTO(card aihelper.ChangeCard) dto.AIChangeCard {
	out := dto.AIChangeCard{ID: card.ID, Status: card.Status, ExpiresAt: card.ExpiresAt, Actions: make([]dto.AIChangeAction, len(card.Actions))}
	for i, a := range card.Actions {
		out.Actions[i] = dto.AIChangeAction{Method: a.Method, Path: a.Path, BodyJSON: string(a.Body), Reason: a.Reason, Pattern: a.Pattern, Impact: string(a.Impact)}
	}
	for _, result := range card.Results {
		out.Results = append(out.Results, dto.AIChangeResult{Status: result.Status, HTTPStatus: result.HTTPStatus, BodyJSON: string(result.Body)})
	}
	return out
}

func (a *apiHandlers) aiChangeDecision(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Decision string `json:"decision"`
	}
	if !decodeStrictJSONBody(w, r, &body) {
		return
	}
	if body.Decision != "confirm" && body.Decision != "ignore" {
		writeProductError(w, http.StatusBadRequest, messages.ErrorAIChangeDecisionInvalid, "choose confirm or ignore", nil)
		return
	}
	id, err := a.authenticateIdentity(r)
	if err != nil {
		a.writeManagementAuthError(w, err)
		return
	}
	card, err := a.aiChanges.Take(chi.URLParam(r, "id"), changeOwner(id), time.Now().UTC())
	if err != nil {
		writeProductError(w, http.StatusConflict, messages.ErrorAIChangeUnavailable, "action unavailable, expired or already consumed", nil)
		return
	}
	if body.Decision == "ignore" {
		card.Status = "ignored"
		writeJSON(w, http.StatusOK, changeCardDTO(card))
		return
	}
	reader := a.changeReaderFor(r, aihelper.ChangeAutoAll)
	result := reader.session.Execute(r.Context(), card.Actions)
	result.ID = card.ID
	result.ExpiresAt = card.ExpiresAt
	writeJSON(w, http.StatusOK, changeCardDTO(result))
}

// tokenAllowsImpact is the shared route classification projected onto a token.
// Legacy write retains its existing range; legacy read keeps its method limit.
// Neither legacy value is silently migrated to a stronger new capability.
func tokenAllowsImpact(token *store.PlatformToken, method, pattern string) bool {
	if token == nil {
		return true
	}
	impact := aihelper.Classify(method, pattern)
	// These GET routes hand out credentials or open an interactive session;
	// HTTP method does not turn them into a read capability.
	if method == http.MethodGet && aihelper.SensitiveTokenGET(pattern) {
		return false
	}
	switch token.Scope {
	case store.PlatformTokenWrite:
		return true
	case store.PlatformTokenRead:
		return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
	case store.PlatformTokenReversibleWrite, store.PlatformTokenAllWrite:
		// The assistant's caller-controlled mode and exact saved requests are
		// checked inside these orchestration endpoints and again by each route.
		if pattern == "/api/v1/ai/ask" || pattern == "/api/v1/ai/changes/{id}/decision" {
			return true
		}
		return impact == aihelper.Read || impact == aihelper.Reversible || token.Scope == store.PlatformTokenAllWrite && impact == aihelper.Irreversible
	}
	return false
}

// resolveRequestPattern uses the concrete path, since chi middleware can run
// before RoutePattern is populated. Unknown extension routes fail closed for
// new token levels until their capability is explicitly declared.
func resolveRequestPattern(r *http.Request) string {
	if rc := chi.RouteContext(r.Context()); rc != nil && rc.Routes != nil {
		method := r.Method
		if method == http.MethodHead {
			method = http.MethodGet
		}
		return rc.Routes.Find(chi.NewRouteContext(), method, strings.TrimSuffix(r.URL.Path, "/"))
	}
	return ""
}
