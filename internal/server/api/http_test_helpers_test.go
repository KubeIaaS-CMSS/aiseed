package api

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// newIPv4TestServer avoids httptest.NewServer's default [::1] listener.
// Some macOS test sandboxes allow TCP over 127.0.0.1 but reject binding the
// IPv6 loopback socket, while the SSE tests only need a local HTTP endpoint.
func newIPv4TestServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen on IPv4 loopback: %v", err)
	}
	server := httptest.NewUnstartedServer(handler)
	server.Listener = listener
	server.Start()
	return server
}
