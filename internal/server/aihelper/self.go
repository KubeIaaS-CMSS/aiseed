package aihelper

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"
)

// ErrNoLoopback is what an ask answered by a model of this platform reports
// when the server binds no port it can reach itself on. The platform's own
// entry is the only way such an ask is answered (ADR 0025), so there is
// nothing to fall back to.
var ErrNoLoopback = errors.New("the server binds no port it can reach itself on")

// NewClientSelf builds a client for the platform's own entry: a request the
// server makes to itself over loopback, the way a server-origin evaluation
// reaches the /v1 gateway. It is the one client that does not go through the
// outbound policy, because the call never leaves the machine - what it may
// reach is bounded by the address instead, which must be a plain http address
// on a loopback IP.
//
// No proxy is used and no redirect is followed: either would carry this
// client's narrow trust to a destination the check above never saw.
func NewClientSelf(ep Endpoint) (*Client, error) {
	parsed, err := url.Parse(ep.BaseURL)
	if err != nil || parsed.User != nil || parsed.Scheme != "http" || parsed.Host == "" {
		return nil, fmt.Errorf("self endpoint must be an http address on loopback")
	}
	ip := net.ParseIP(parsed.Hostname())
	if ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("self endpoint must be an http address on loopback")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{
		ep:     ep,
		http:   &http.Client{Timeout: 120 * time.Second, Transport: transport, CheckRedirect: noRedirect},
		stream: &http.Client{Transport: transport, CheckRedirect: noRedirect},
	}, nil
}
