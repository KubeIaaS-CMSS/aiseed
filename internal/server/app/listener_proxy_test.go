package app

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/proxyproto"
	"aiseed.ai/aiseed/internal/server/serverconfig"
)

// socketEntryListener preserves real TCP IO while standing for the address
// of a trusted load balancer. Loopback is deliberately impossible to trust.
type socketEntryListener struct{ net.Listener }
type socketEntryConn struct{ net.Conn }

func (c socketEntryConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("192.0.2.10"), Port: 1234}
}
func (l socketEntryListener) Accept() (net.Conn, error) {
	c, e := l.Listener.Accept()
	if e != nil {
		return nil, e
	}
	return socketEntryConn{c}, nil
}

func TestProxyArrivalCannotGrantHTTPProxyTrust(t *testing.T) {
	for _, header := range []string{
		"PROXY TCP4 127.0.0.1 192.0.2.20 123 8800\r\n",
		"PROXY UNKNOWN\r\n",
		string([]byte("\r\n\r\n\x00\r\nQUIT\n\x21\x00\x00\x00")),
	} {
		t.Run(fmt.Sprintf("%x", header), func(t *testing.T) {
			raw, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			sources, err := proxyproto.ParseSources([]string{"192.0.2.10"})
			if err != nil {
				t.Fatal(err)
			}
			ln := newTrackingListener(proxyListener(socketEntryListener{raw}, sources, newProxyRefusalLog(nil)), serverconfig.Functions)
			proxies, _ := auth.NewProxyTrust("127.0.0.1/32,192.0.2.10/32", func() bool { return true })
			type result struct {
				remote, peer     string
				trusted, relayed bool
			}
			got := make(chan result, 1)
			server := &http.Server{ConnContext: connFunctions, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				r = withArrival(r)
				got <- result{r.RemoteAddr, auth.SocketPeer(r), proxies.Peer(r), auth.Relayed(r)}
				w.WriteHeader(http.StatusNoContent)
			})}
			done := make(chan error, 1)
			go func() { done <- server.Serve(ln) }()
			t.Cleanup(func() { _ = server.Close(); <-done })
			c, err := net.Dial("tcp", raw.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(3 * time.Second))
			_, err = io.WriteString(c, header+"GET /api/v1/nodes HTTP/1.1\r\nHost: console.test\r\nX-Forwarded-For: 198.51.100.99\r\nX-Forwarded-Proto: https\r\nConnection: close\r\n\r\n")
			if err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(c), nil)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			select {
			case r := <-got:
				if r.trusted || !r.relayed || r.peer != "192.0.2.10:1234" {
					t.Fatalf("arrival=%+v", r)
				}
				if strings.HasPrefix(header, "PROXY TCP4") && r.remote != "127.0.0.1:123" {
					t.Fatalf("client=%s", r.remote)
				}
			case <-time.After(time.Second):
				t.Fatal("handler did not run")
			}
		})
	}
}

func TestLoopbackNeedsNoProxyHeader(t *testing.T) {
	lns, err := listenAll([]serverconfig.Binding{{Addr: "127.0.0.1:0", Functions: serverconfig.Functions}})
	if err != nil {
		t.Fatal(err)
	}
	ln := lns[0]
	defer closeAll(lns)
	s := &http.Server{ConnContext: connFunctions, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = withArrival(r)
		if auth.Relayed(r) || netip.MustParseAddrPort(auth.SocketPeer(r)).Addr().IsLoopback() == false {
			t.Error("direct loopback was relayed")
		}
		w.WriteHeader(http.StatusNoContent)
	})}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ln) }()
	defer func() { _ = s.Close(); <-done }()
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + ln.Addr().String() + "/health")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatal(resp.StatusCode)
	}
}

func TestInvalidProxyTrustFailsBeforeCreatingDataDirectory(t *testing.T) {
	for _, entries := range []string{"0.0.0.0/0", "127.0.0.1", "::1", "0.0.0.0", "bad"} {
		path := t.TempDir() + "/uncreated"
		if a, err := New(Config{DataDir: path, ProxyProtocolFrom: entries}, nil); err == nil {
			_ = a.Close()
			t.Fatalf("accepted %q", entries)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("data directory created: %v", err)
		}
	}
}
