package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/agent/app"
	"aiseed.ai/aiseed/internal/agent/nodeenroll"
	"aiseed.ai/aiseed/internal/agentconf"
)

func TestConfigureRecordsASharedEnrollmentToken(t *testing.T) {
	state := t.TempDir()
	if err := configure([]string{"--state", state, "--server", "https://gw:8800", "--enroll"}, strings.NewReader("shared-token\n"), io.Discard); err != nil {
		t.Fatal(err)
	}
	conf, err := agentconf.Load(state)
	if err != nil {
		t.Fatal(err)
	}
	if conf.EnrollToken != "shared-token" || conf.Token != "" {
		t.Fatalf("configuration = %+v, want only an enrollment token", conf)
	}
	if err := conf.Validate(); err != nil {
		t.Fatalf("enrollment configuration does not validate: %v", err)
	}
}

func TestNodeEnrollAcquireTokenSetsTheNodeTokenAndReenroll(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req["token"] != "shared-token" {
			t.Errorf("enrollment token = %q", req["token"])
		}
		_ = json.NewEncoder(w).Encode(nodeenroll.Identity{NodeUUID: req["node_uuid"], NodeToken: "node-token"})
	}))
	defer srv.Close()
	state := t.TempDir()
	conf := agentconf.Config{Server: srv.URL, EnrollToken: "shared-token"}
	cfg := &app.Config{}
	if err := nodeEnrollAcquireToken(quietLog(), &conf, cfg, state); err != nil {
		t.Fatal(err)
	}
	if conf.Token != "node-token" || conf.EnrollToken != "" {
		t.Fatalf("configuration = %+v, want a node token only", conf)
	}
	if err := conf.Validate(); err != nil {
		t.Fatalf("enrolled configuration does not validate: %v", err)
	}
	if cfg.Reenroll == nil {
		t.Fatal("no re-enrollment hook was installed")
	}
	token, err := cfg.Reenroll(context.Background())
	if err != nil || token != "node-token" {
		t.Fatalf("Reenroll = %q, %v", token, err)
	}
}

// A host the server already knows keeps the identity it saved and gets no
// re-enrollment hook: the shared token never re-issues a node's credential,
// so asking again could only be refused the same way.
func TestNodeEnrollAcquireTokenKeepsTheSavedIdentityOfAnEnrolledHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"already enrolled","code":"NODE_ENROLL_REFUSED","params":{"reason":"already_enrolled"}}`))
	}))
	defer srv.Close()
	state := t.TempDir()
	if err := os.WriteFile(filepath.Join(state, nodeenroll.IdentityFile),
		[]byte(`{"node_uuid":"`+strings.Repeat("a", 32)+`","node_token":"saved-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	conf := agentconf.Config{Server: srv.URL, EnrollToken: "shared-token"}
	cfg := &app.Config{}
	if err := nodeEnrollAcquireToken(quietLog(), &conf, cfg, state); err != nil {
		t.Fatal(err)
	}
	if conf.Token != "saved-token" || conf.EnrollToken != "" {
		t.Fatalf("configuration = %+v, want the saved node token", conf)
	}
	if cfg.Reenroll != nil {
		t.Fatal("an enrolled host was given a re-enrollment hook")
	}
}

// A host with no saved identity cannot fall back when the server refuses, and
// says so instead of starting without a credential.
func TestNodeEnrollAcquireTokenFailsForANewHostTheServerRefuses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"revoked","code":"NODE_ENROLL_REFUSED","params":{"reason":"unknown_token"}}`))
	}))
	defer srv.Close()
	conf := agentconf.Config{Server: srv.URL, EnrollToken: "shared-token"}
	cfg := &app.Config{}
	err := nodeEnrollAcquireToken(quietLog(), &conf, cfg, t.TempDir())
	if err == nil || conf.Token != "" {
		t.Fatalf("a refused new host = %+v, err=%v, want a failure and no token", conf, err)
	}
}
