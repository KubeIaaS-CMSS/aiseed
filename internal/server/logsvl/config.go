package logsvl

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"aiseed.ai/aiseed/internal/server/logstore"
)

// reservedHeaders are set by the store itself.
var reservedHeaders = map[string]bool{"content-type": true, "content-encoding": true, "content-length": true, "host": true}

// InsertURL validates an endpoint and returns the URL batches are posted
// to: VictoriaLogs' jsonline insert endpoint.
func InsertURL(endpoint string) (string, error) {
	raw := strings.TrimSpace(endpoint)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("endpoint must be an http(s) URL without credentials, query or fragment, like http://vlogs:9428")
	}
	path := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(path, insertPath) {
		path += insertPath
	}
	u.Path = path
	return u.String(), nil
}

// ConfigError says which part of a configuration is wrong.
type ConfigError struct {
	// Field is "endpoint" or "header".
	Field  string
	Header string // set when Field is "header"
	Msg    string
}

func (e *ConfigError) Error() string { return e.Msg }

// ValidateEndpoint reports what is wrong with an endpoint (a *ConfigError).
func ValidateEndpoint(endpoint string) error {
	if _, err := InsertURL(endpoint); err != nil {
		return &ConfigError{Field: "endpoint", Msg: err.Error()}
	}
	return nil
}

// ValidateHeaders reports what is wrong with a header set (a *ConfigError):
// a stored header must be valid even while the endpoint is still half
// written.
func ValidateHeaders(headers map[string]string) error {
	for name, value := range headers {
		switch {
		case !validHeaderName(name):
			return &ConfigError{Field: "header", Header: name, Msg: fmt.Sprintf("header name %q is not a valid HTTP header name", name)}
		case reservedHeaders[strings.ToLower(name)]:
			return &ConfigError{Field: "header", Header: name, Msg: fmt.Sprintf("header %q is set by the store", name)}
		case strings.ContainsAny(value, "\r\n\x00"):
			return &ConfigError{Field: "header", Header: name, Msg: fmt.Sprintf("header %q has a line break in its value", name)}
		}
	}
	return nil
}

func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0) {
			return false
		}
	}
	return true
}

// Test posts one log line to the draft endpoint with the draft headers,
// once, without retries. It neither uses nor changes the reader's
// configuration, endpoint, spool or counters — it answers whether VL
// would accept the setting as entered.
func (r *Reader) Test(ctx context.Context, endpoint string, headers map[string]string) error {
	if err := ValidateEndpoint(endpoint); err != nil {
		return err
	}
	if err := ValidateHeaders(headers); err != nil {
		return err
	}
	u, _ := InsertURL(endpoint)
	payload := encodeBatch([]logstore.Entry{{
		TimeMS:   time.Now().UnixMilli(),
		Instance: "aiseed",
		Level:    "info",
		Source:   logstore.SourceInstance,
		Line:     "aiseed logsvl connection test",
	}})
	hdrs := make(map[string]string, len(headers))
	for k, v := range headers {
		hdrs[k] = v
	}
	return r.post(ctx, u, hdrs, payload)
}
