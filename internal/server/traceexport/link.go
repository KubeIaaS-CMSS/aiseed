package traceexport

import (
	"net/url"
	"strings"
)

const traceIDPlaceholder = "{trace_id}"

// ValidPublicTraceLink reports whether a trace link can be published in the
// tenant monitor. The destination still needs its own access control.
func ValidPublicTraceLink(link string) bool {
	if link == "" {
		return true
	}
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.ForceQuery || strings.ContainsAny(u.Host, "{}") ||
		strings.ContainsAny(link, "#\\") {
		return false
	}
	if u.RawQuery == "" {
		// Literal braces in a URL path are preserved in RawPath by net/url.
		return strings.Contains(u.RawPath, traceIDPlaceholder)
	}
	// Only publish links with trace ID query values, never static query values.
	// The frontend substitutes the literal placeholder, not an escaped one.
	if strings.Contains(u.RawQuery, "%") {
		return false
	}
	params, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(params) == 0 {
		return false
	}
	for key, values := range params {
		if strings.TrimSpace(key) == "" || strings.ContainsAny(key, "{}") {
			return false
		}
		for _, value := range values {
			if value != traceIDPlaceholder {
				return false
			}
		}
	}
	return true
}
