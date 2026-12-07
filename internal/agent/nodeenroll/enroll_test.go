package nodeenroll

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnrollKeepsOneIdentityAcrossStarts(t *testing.T) {
	var requests []map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/nodes/enroll" || r.Method != http.MethodPost {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		var req map[string]string
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		requests = append(requests, req)
		_ = json.NewEncoder(w).Encode(Identity{NodeUUID: req["node_uuid"], NodeToken: "node-token"})
	}))
	defer srv.Close()

	state := t.TempDir()
	first, err := Enroll(context.Background(), srv.Client(), srv.URL, "shared-token", "gpu-1", state)
	if err != nil {
		t.Fatal(err)
	}
	if first.NodeUUID == "" || first.NodeToken != "node-token" {
		t.Fatalf("identity = %+v", first)
	}
	if len(requests) != 1 || requests[0]["token"] != "shared-token" || requests[0]["name"] != "gpu-1" || requests[0]["server_url"] != srv.URL {
		t.Fatalf("requests = %+v", requests)
	}
	info, err := os.Stat(filepath.Join(state, IdentityFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("identity file mode = %v, err=%v", info, err)
	}

	second, err := Enroll(context.Background(), srv.Client(), srv.URL, "shared-token", "", state)
	if err != nil {
		t.Fatal(err)
	}
	if second != first {
		t.Fatalf("second identity = %+v, want %+v", second, first)
	}
	if len(requests) != 2 || requests[1]["node_uuid"] != first.NodeUUID {
		t.Fatalf("second request did not reuse the UUID: %+v", requests)
	}
}

func TestEnrollReportsARefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"revoked","code":"NODE_ENROLL_REFUSED","params":{"reason":"unknown_token"}}`))
	}))
	defer srv.Close()
	_, err := Enroll(context.Background(), srv.Client(), srv.URL, "shared-token", "gpu-1", t.TempDir())
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Reason != "unknown_token" {
		t.Fatalf("error = %v, want a refusal", err)
	}
	if AlreadyEnrolled(err) {
		t.Fatal("an unknown token was read as an existing node")
	}
}

// A host the server already knows is refused with 409 and no credential: the
// shared token must not be able to mint a node token for an existing node.
func TestEnrollReportsAnAlreadyEnrolledNode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"already enrolled","code":"NODE_ENROLL_REFUSED","params":{"reason":"already_enrolled"}}`))
	}))
	defer srv.Close()
	state := t.TempDir()
	saved := Identity{NodeUUID: strings.Repeat("a", 32), NodeToken: "node-token"}
	if err := writeIdentity(state, saved); err != nil {
		t.Fatal(err)
	}
	id, err := Enroll(context.Background(), srv.Client(), srv.URL, "shared-token", "gpu-1", state)
	if id != (Identity{}) || !AlreadyEnrolled(err) {
		t.Fatalf("enroll = %+v, err=%v, want already enrolled and no identity", id, err)
	}
	kept, err := ReadIdentity(state)
	if err != nil || kept != saved {
		t.Fatalf("saved identity = %+v, err=%v, want %+v", kept, err, saved)
	}
}

func TestEnrollUsesHostnameWhenNoNameIsGiven(t *testing.T) {
	hostname, err := os.Hostname()
	if err != nil {
		t.Skip(err)
	}
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		_ = json.NewDecoder(r.Body).Decode(&req)
		got = req["name"]
		_ = json.NewEncoder(w).Encode(Identity{NodeUUID: strings.Repeat("a", 32), NodeToken: "token"})
	}))
	defer srv.Close()
	if _, err := Enroll(context.Background(), srv.Client(), srv.URL, "shared", "", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if got != hostname {
		t.Fatalf("name = %q, want hostname %q", got, hostname)
	}
}
