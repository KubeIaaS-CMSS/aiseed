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

// The enroll request carries the machine's proof when the agent can read it,
// and omits it where it cannot: the server answers the old way for such a
// host (ADR 0088 decision 5's exception is proof-gated, not assumed).
func TestEnrollCarriesTheMachineProof(t *testing.T) {
	for _, tc := range []struct {
		name  string
		uuid  string
		carry bool
	}{
		{"readable", "4c4c4544-0042-3510-8051-b4c04f4e3432", true},
		{"unreadable", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withSystemUUID(t, tc.uuid)
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req map[string]string
				_ = json.NewDecoder(r.Body).Decode(&req)
				got = req["host_system_uuid"]
				_ = json.NewEncoder(w).Encode(Identity{NodeUUID: req["node_uuid"], NodeToken: "node-token"})
			}))
			defer srv.Close()
			if _, err := Enroll(context.Background(), srv.Client(), srv.URL, "shared-token", "gpu-1", t.TempDir()); err != nil {
				t.Fatal(err)
			}
			if tc.carry && got != tc.uuid {
				t.Fatalf("host_system_uuid = %q, want %q", got, tc.uuid)
			}
			if !tc.carry && got != "" {
				t.Fatalf("host_system_uuid = %q, want it omitted", got)
			}
		})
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

func withSystemUUID(t *testing.T, uuid string) {
	t.Helper()
	prev := SystemUUID
	SystemUUID = func() string { return uuid }
	t.Cleanup(func() { SystemUUID = prev })
}

// An identity saved here names the machine it was saved on, so the same
// state directory restored on the same machine is still that node.
func TestEnrollRecordsTheMachineOnTheIdentity(t *testing.T) {
	withSystemUUID(t, "4c4c4544-0042-3510-8051-b4c04f4e3432")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(Identity{NodeUUID: req["node_uuid"], NodeToken: "node-token"})
	}))
	defer srv.Close()
	state := t.TempDir()
	if _, err := Enroll(context.Background(), srv.Client(), srv.URL, "shared-token", "gpu-1", state); err != nil {
		t.Fatal(err)
	}
	id, err := ReadIdentity(state)
	if err != nil || id.HostSystemUUID != "4c4c4544-0042-3510-8051-b4c04f4e3432" {
		t.Fatalf("saved identity = %+v, err=%v", id, err)
	}
	withSystemUUID(t, "11111111-2222-3333-4444-555555555555")
	if !FromAnotherHost(state) {
		t.Fatal("the same directory on another machine is not another host")
	}
}

func TestFromAnotherHost(t *testing.T) {
	const mine = "4c4c4544-0042-3510-8051-b4c04f4e3432"
	write := func(t *testing.T, saved string) string {
		t.Helper()
		state := t.TempDir()
		if err := writeIdentity(state, Identity{NodeUUID: strings.Repeat("a", 32), NodeToken: "node-token", HostSystemUUID: saved}); err != nil {
			t.Fatal(err)
		}
		return state
	}
	for name, tc := range map[string]struct {
		saved, here string
		want        bool
	}{
		"a copy on another machine":      {"11111111-2222-3333-4444-555555555555", mine, true},
		"the machine it was saved on":    {mine, mine, false},
		"a host that reports no UUID":    {mine, "", false},
		"a file that predates the field": {"", mine, false},
		"neither reports one":            {"", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			withSystemUUID(t, tc.here)
			state := write(t, tc.saved)
			if got := FromAnotherHost(state); got != tc.want {
				t.Fatalf("FromAnotherHost = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestForgetIdentity(t *testing.T) {
	state := t.TempDir()
	if err := ForgetIdentity(state); err != nil {
		t.Fatalf("forgetting a missing identity: %v", err)
	}
	if err := writeIdentity(state, Identity{NodeUUID: strings.Repeat("a", 32), NodeToken: "node-token"}); err != nil {
		t.Fatal(err)
	}
	if err := ForgetIdentity(state); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadIdentity(state); err == nil {
		t.Fatal("the identity is still readable")
	}
}
