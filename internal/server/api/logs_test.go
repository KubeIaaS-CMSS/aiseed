package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestWriteSSELogLineUsesPlainTextPayload(t *testing.T) {
	var got bytes.Buffer
	if err := writeSSELogLine(&got, "INFO <ok>\x1b[32mready\x1b[0m"); err != nil {
		t.Fatal(err)
	}
	want := "data: INFO <ok>\x1b[32mready\x1b[0m\n\n"
	if got.String() != want {
		t.Fatalf("SSE payload = %q, want %q", got.String(), want)
	}
}

func TestWriteSSELogLinePrefixesEmbeddedLines(t *testing.T) {
	var got bytes.Buffer
	if err := writeSSELogLine(&got, "first\nsecond\r"); err != nil {
		t.Fatal(err)
	}
	if want := "data: first\ndata: second\n\n"; got.String() != want {
		t.Fatalf("SSE payload = %q, want %q", got.String(), want)
	}
}

type logtailProbeStreams struct {
	noStorageStreams
	opened bool
}

func (s *logtailProbeStreams) OpenLogtail(context.Context, string, string) (net.Conn, error) {
	s.opened = true
	return nil, errors.New("logtail should not have been opened")
}

func (logtailProbeStreams) OpenLargeFileRead(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New("large file read should not have been opened")
}

func (logtailProbeStreams) UpgradeAgent(string, string, string) (bool, error) { return false, nil }

func TestInstanceLogsChecksTenantNodeGrantBeforeOpeningStream(t *testing.T) {
	st, err := store.Open("file:logs-grant-check?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	tenant, err := st.DefaultTenant()
	if err != nil {
		t.Fatal(err)
	}
	node, _, err := st.CreateNodePending("logtail-grant-check", "agent_dial")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(&store.Deployment{TenantID: tenant.ID, Name: "logtail-grant-check", ServedName: "logtail-grant-check"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Create(&store.Instance{UUID: "logtail-grant-check", DeploymentID: dep.ID, NodeID: node.ID}).Error; err != nil {
		t.Fatal(err)
	}
	streams := &logtailProbeStreams{}
	h := &apiHandlers{d: Deps{Store: st, NodeStreams: streams}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/instances/logtail-grant-check/logs", nil)
	req = req.WithContext(auth.WithPrincipal(req.Context(), auth.Principal{TenantID: tenant.ID, TenantRole: auth.TenantRoleViewer}))
	rec := httptest.NewRecorder()
	h.instanceLogs(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if streams.opened {
		t.Fatal("opened logtail stream without a tenant node grant")
	}
}

type logFlushRecorder struct {
	*httptest.ResponseRecorder
	flushed chan struct{}
}

func (w *logFlushRecorder) Flush() {
	w.ResponseRecorder.Flush()
	select {
	case w.flushed <- struct{}{}:
	default:
	}
}

type idleLogStream struct {
	logtailProbeStreams
	conn net.Conn
}

func (s *idleLogStream) OpenLogtail(context.Context, string, string) (net.Conn, error) {
	return s.conn, nil
}

func TestInstanceLogsClosesIdleTunnelOnGrantRevocation(t *testing.T) {
	old := streamAuthRecheck
	streamAuthRecheck = time.Hour
	defer func() { streamAuthRecheck = old }()
	st, signer, login := newSessionRouter(t)
	_, bearer := sessionLogin(t, login, "aiseed-test-password-2026")
	tenant, err := st.DefaultTenant()
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("log-source", store.HashToken("log-source"), "source")
	if err != nil {
		t.Fatal(err)
	}
	grantTestNode(t, st, node)
	dep, err := st.CreateDeployment(&store.Deployment{TenantID: tenant.ID, Name: "logs", ServedName: "logs"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInstance(&store.Instance{UUID: "tail", DeploymentID: dep.ID, NodeID: node.ID}); err != nil {
		t.Fatal(err)
	}
	local, agent := net.Pipe()
	defer agent.Close()
	h := Router(Deps{Store: st, AuthSigner: signer, Bus: st.Bus, NodeStreams: &idleLogStream{conn: local}})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/instances/tail/logs", nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	rec := &logFlushRecorder{httptest.NewRecorder(), make(chan struct{}, 1)}
	done := make(chan struct{})
	go func() { defer close(done); h.ServeHTTP(rec, req) }()
	defer func() { cancel(); <-done }()
	if err := agent.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(agent, "first\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-rec.flushed:
	case <-ctx.Done():
		t.Fatal("first log frame not received")
	}
	if err := st.RevokeTenantResource(tenant.ID, node.ID, store.ResourceTypeNode); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		if rec.Code != 200 || rec.Body.String() != "data: first\n\n" {
			t.Fatalf("log: %d %s", rec.Code, rec.Body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("grant revocation did not wake idle log stream")
	}
}
