package aihelper

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// modelsPath is the OpenAI-compatible listing an endpoint serves next to
// /chat/completions. A model served inside this platform exposes the same
// route on its gateway, so the connection dialog can fill the model field
// with exactly the names the assistant can call.
const modelsPath = "/models"

// ModelsResult is what asking an endpoint for its models established. Outcome
// is a stable code the console words in its own language; Models is the list
// of served model ids, present on success. Detail is the endpoint's own short
// answer (never the key) and Status its HTTP status when it spoke at all.
type ModelsResult struct {
	Outcome ModelsOutcome
	Status  int
	Detail  string
	Models  []string
}

// ModelsOutcome is the small set of results an operator acts on differently,
// mirroring ProbeOutcome: a wrong address, a refused host, a bad key, or a
// fine answer. Anything else is reported generically rather than guessing.
type ModelsOutcome string

const (
	ModelsOK         ModelsOutcome = "ok"
	ModelsConnection ModelsOutcome = "connection"
	ModelsBlocked    ModelsOutcome = "blocked"
	ModelsAuth       ModelsOutcome = "auth"
	ModelsHTTP       ModelsOutcome = "http"
)

// ModelsURL answers the /models listing address for a base address: the path
// appended to the base's path, not to the end of the string, so an Azure-style
// query on the base stays with the listing the way ChatCompletionsURL keeps it
// with a chat call.
func ModelsURL(base string) (string, error) {
	normalized, _ := NormalizeBaseURL(base)
	u, err := url.Parse(normalized)
	if err != nil {
		return "", err
	}
	u.Path, u.RawPath = strings.TrimRight(u.Path, "/")+modelsPath, ""
	return u.String(), nil
}

// modelsEnvelope is the OpenAI {"data":[{"id":"..."}]} shape. A served model
// list never needs more from an entry than its id; extra fields are ignored.
type modelsEnvelope struct {
	Data []struct {
		ID string `json:"id"`
	} `json:"data"`
}

// Models asks the endpoint which models it serves, through the same transport
// and outbound policy a chat call uses, so a listing the dialog offers is one
// the assistant can actually reach. It stores nothing and never returns the
// key. The caller bounds it with a context.
func (c *Client) Models(ctx context.Context) ModelsResult {
	call, err := ModelsURL(c.ep.BaseURL)
	if err != nil {
		return ModelsResult{Outcome: ModelsConnection, Detail: c.redact(err.Error())}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, call, nil)
	if err != nil {
		return ModelsResult{Outcome: ModelsConnection, Detail: c.redact(err.Error())}
	}
	req.Header.Set("Authorization", "Bearer "+c.ep.APIKey)
	resp, err := c.http.Do(req)
	if err != nil {
		outcome := ModelsConnection
		if outboundFailure(err) == ProbeBlocked {
			outcome = ModelsBlocked
		}
		return ModelsResult{Outcome: outcome, Detail: c.redact(transportDetail(err))}
	}
	defer c.http.CloseIdleConnections()
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	answered := ModelsResult{Status: resp.StatusCode, Detail: c.redact(boundedText(raw))}
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		var env modelsEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			answered.Outcome, answered.Detail = ModelsHTTP, "the endpoint did not answer with a model list"
			return answered
		}
		models := make([]string, 0, len(env.Data))
		for _, m := range env.Data {
			if id := strings.TrimSpace(m.ID); id != "" {
				models = append(models, id)
			}
		}
		answered.Outcome, answered.Models, answered.Detail = ModelsOK, models, ""
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		answered.Outcome = ModelsAuth
	default:
		answered.Outcome = ModelsHTTP
	}
	return answered
}
