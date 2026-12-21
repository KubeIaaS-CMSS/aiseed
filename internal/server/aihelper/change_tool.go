package aihelper

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// APIChanger is available only on the runner's request-scoped API adapter.
// BuiltinTools and MCP deliberately do not expose it.
type APIChanger interface {
	Change(context.Context, []ChangeAction) (ChangeCard, error)
}

func changeAPITool() Tool {
	return Tool{Name: "change_api", Description: "Find available platform operations with query, or propose up to five ordered actions with actions (choose exactly one). Discovery returns resolved route patterns and impact; fill path parameters from reads. For example PUT /api/v1/deployments/{id}/replicas takes {replicas:N}; start/stop/sleep/wake use POST on that deployment action path. Use POST /api/v1/evaluate to preview deployment settings; PUT /api/v1/deployments/{id}?dry_run=1 previews an edit. All requests still undergo business validation. The caller's permission mode determines execution or a confirmation card. Never confirm a card yourself. Failure stops later actions. Use evaluate/preflight to preview. Credential and security operations are forbidden.", Schema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"keywords to find available change routes"},"actions":{"type":"array","minItems":1,"maxItems":5,"items":{"type":"object","properties":{"method":{"type":"string","enum":["POST","PUT","PATCH","DELETE"]},"path":{"type":"string"},"body":{"type":"object"},"reason":{"type":"string"}},"required":["method","path","reason"],"additionalProperties":false}}},"oneOf":[{"required":["actions"]},{"required":["query"]}],"additionalProperties":false}`), Call: func(ctx context.Context, env ToolEnv, args json.RawMessage) (string, error) {
		var input struct {
			Query   string `json:"query"`
			Actions []struct {
				Method string          `json:"method"`
				Path   string          `json:"path"`
				Body   json.RawMessage `json:"body"`
				Reason string          `json:"reason"`
			} `json:"actions"`
		}
		decoder := json.NewDecoder(bytes.NewReader(args))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			return "", err
		}
		var extra any
		if decoder.Decode(&extra) != io.EOF {
			return "", ErrChangeDenied
		}
		if input.Query != "" {
			if len(input.Actions) > 0 {
				return "", ErrChangeDenied
			}
			return searchChangeOperations(input.Query), nil
		}
		if env == nil {
			return "", ErrChangeDenied
		}
		changer, ok := env.API().(APIChanger)
		if !ok {
			return "", ErrChangeDenied
		}
		actions := make([]ChangeAction, len(input.Actions))
		for i, a := range input.Actions {
			actions[i] = ChangeAction{Method: a.Method, Path: a.Path, Body: a.Body, Reason: a.Reason}
		}
		card, err := changer.Change(ctx, actions)
		if err != nil {
			return "", err
		}
		out, err := json.Marshal(card)
		return string(out), err
	}}
}

func searchChangeOperations(query string) string {
	terms := searchTerms(query)
	type match struct {
		operation string
		score     int
	}
	var matches []match
	for operation, impact := range operations {
		if strings.HasPrefix(operation, "GET ") || impact == Forbidden {
			continue
		}
		score := 0
		for _, term := range terms {
			if strings.Contains(strings.ToLower(operation), term) {
				score++
			}
		}
		if score > 0 || len(terms) == 0 {
			matches = append(matches, match{operation, score})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].operation < matches[j].operation
	})
	var out strings.Builder
	for i, hit := range matches {
		if i == searchAPIResults {
			break
		}
		fmt.Fprintf(&out, "%s [%s]\n", hit.operation, operations[hit.operation])
	}
	if out.Len() == 0 {
		return "no available operation matches"
	}
	return out.String()
}
