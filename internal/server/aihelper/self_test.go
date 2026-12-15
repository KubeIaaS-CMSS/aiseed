package aihelper

import (
	"errors"
	"net/http"
	"testing"
)

// The self client is the one client that skips the outbound policy, so what it
// may reach is bounded by the address alone: a plain http address on a loopback
// IP. Anything else - another host, TLS, a login in the address - is refused
// rather than trusted.
func TestNewClientSelfOnlyTakesLoopbackHTTP(t *testing.T) {
	for _, base := range []string{
		"https://127.0.0.1:8800/api/v1/playground/v1",
		"http://10.0.0.1:8800/api/v1/playground/v1",
		"http://example.test/api/v1/playground/v1",
		"http://user:pass@127.0.0.1:8800/api/v1/playground/v1",
		"127.0.0.1:8800/api/v1/playground/v1",
		"",
	} {
		if _, err := NewClientSelf(Endpoint{BaseURL: base}); err == nil {
			t.Errorf("NewClientSelf(%q) accepted an address that is not loopback http", base)
		}
	}
	for _, base := range []string{
		"http://127.0.0.1:8800/api/v1/playground/v1",
		"http://[::1]:8800/api/v1/playground/v1",
	} {
		if _, err := NewClientSelf(Endpoint{BaseURL: base}); err != nil {
			t.Errorf("NewClientSelf(%q) = %v, want a client", base, err)
		}
	}
}

// The self client follows no redirect: following one would carry its narrow
// trust to a destination the address check never saw.
func TestNewClientSelfFollowsNoRedirect(t *testing.T) {
	client, err := NewClientSelf(Endpoint{BaseURL: "http://127.0.0.1:8800/api/v1/playground/v1"})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]*http.Client{"chat": client.http, "stream": client.stream} {
		if c.CheckRedirect == nil {
			t.Fatalf("%s client has no redirect policy", name)
		}
		if err := c.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
			t.Fatalf("%s client redirect policy = %v, want ErrUseLastResponse", name, err)
		}
	}
}
