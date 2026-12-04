package tsdbvm

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"aiseed.ai/aiseed/internal/server/tsdb"
)

// reservedHeaders are set by the store itself.
var reservedHeaders = map[string]bool{"content-type": true, "content-encoding": true, "content-length": true, "host": true}

// ImportURL validates an endpoint and returns the URL batches are posted
// to: the VictoriaMetrics JSON line import endpoint
// (https://docs.victoriametrics.com/url-examples/).
func ImportURL(endpoint string) (string, error) {
	raw := strings.TrimSpace(endpoint)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("endpoint must be an http(s) URL without credentials, query or fragment, like http://vm:8428")
	}
	path := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(path, "/api/v1/import") {
		path += "/api/v1/import"
	}
	u.Path = path
	return u.String(), nil
}

// ConfigError says which part of a configuration is wrong.
type ConfigError struct {
	// Field is "endpoint" or "header".
	Field string
	// Header names the header at fault (Field "header").
	Header string
	Msg    string
}

func (e *ConfigError) Error() string { return e.Msg }

// ValidateEndpoint reports what is wrong with an endpoint (a *ConfigError).
func ValidateEndpoint(endpoint string) error {
	if _, err := ImportURL(endpoint); err != nil {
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

// Test posts one test sample to endpoint with headers, once, without
// retries. It neither uses nor changes the store's configuration or
// counters — it answers whether VM would accept the setting as entered.
func (s *Store) Test(ctx context.Context, endpoint string, headers map[string]string) error {
	if err := ValidateEndpoint(endpoint); err != nil {
		return err
	}
	if err := ValidateHeaders(headers); err != nil {
		return err
	}
	u, _ := ImportURL(endpoint)
	payload, err := encodeLines([]tsdb.Sample{{
		Metric: "aiseed_tsdbvm_test", Labels: map[string]string{"source": "aiseed"}, Value: 1, TimeMS: time.Now().UnixMilli(),
	}})
	if err != nil {
		return err
	}
	hdrs := make(map[string]string, len(headers))
	for k, v := range headers {
		hdrs[k] = v
	}
	return s.post(ctx, u, hdrs, payload)
}
