package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/store"
)

func enrollBody(t *testing.T, token, uuid, name string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]string{
		"token": token, "node_uuid": uuid, "name": name, "server_url": "https://gw.example",
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestNodeEnrollmentIssueAndSelfRegister(t *testing.T) {
	rig := newTokenRig(t)
	rec := rig.do(rig.session, http.MethodPost, "/api/v1/node-enrollment", `{"server_url":"https://gw.example"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate: %d %s", rec.Code, rec.Body)
	}
	var issued dto.NodeEnrollmentToken
	if err := json.Unmarshal(rec.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	if issued.Token == "" || !issued.Enabled || issued.TokenPrefix != issued.Token[:8] {
		t.Fatalf("issued = %+v", issued)
	}
	// The shared token travels in the environment of sh, never in an argument
	// list ps shows.
	if !strings.Contains(issued.InstallCommand, "AISEED_NODE_ENROLL_TOKEN='"+issued.Token+"' sh -s --") ||
		strings.Contains(issued.InstallCommand, "--enroll-token") ||
		!strings.Contains(issued.InstallCommand, "--server 'https://gw.example'") {
		t.Fatalf("install command = %q", issued.InstallCommand)
	}

	rec = rig.do(rig.session, http.MethodGet, "/api/v1/node-enrollment", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), issued.Token) {
		t.Fatalf("status read leaked the token: %d %s", rec.Code, rec.Body)
	}

	uuid := strings.Repeat("a", 32)
	rec = rig.do("", http.MethodPost, "/api/v1/nodes/enroll", enrollBody(t, issued.Token, uuid, "gpu-1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("enroll: %d %s", rec.Code, rec.Body)
	}
	var enrolled dto.NodeEnrollResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &enrolled); err != nil {
		t.Fatal(err)
	}
	if enrolled.NodeUUID != uuid || enrolled.NodeToken == "" {
		t.Fatalf("enroll response = %+v", enrolled)
	}
	node, err := rig.st.NodeByUUID(uuid)
	if err != nil || node.Token != enrolled.NodeToken || node.State != store.NodeStateConnecting {
		t.Fatalf("stored node = %+v, err=%v", node, err)
	}
	// A UUID the server already knows is refused without a credential: the
	// shared token must not be able to mint a node token for a node whose
	// UUID any signed-in user can read.
	rec = rig.do("", http.MethodPost, "/api/v1/nodes/enroll", enrollBody(t, issued.Token, uuid, "gpu-1"))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "already_enrolled") {
		t.Fatalf("re-enroll: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), enrolled.NodeToken) || strings.Contains(rec.Body.String(), issued.Token) {
		t.Fatalf("the refusal carried a credential: %s", rec.Body)
	}
	if again, err := rig.st.NodeByUUID(uuid); err != nil || again.Token != enrolled.NodeToken {
		t.Fatalf("node after the refused re-enroll = %+v, err=%v", again, err)
	}
}

func TestNodeEnrollmentRefusesUnknownAndRevokedTokens(t *testing.T) {
	rig := newTokenRig(t)
	rec := rig.do("", http.MethodPost, "/api/v1/nodes/enroll", enrollBody(t, "unknown", strings.Repeat("b", 32), "gpu-1"))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), ErrorNodeEnrollRefused) {
		t.Fatalf("unknown token: %d %s", rec.Code, rec.Body)
	}
	rec = rig.do(rig.session, http.MethodPost, "/api/v1/node-enrollment", `{"server_url":"https://gw.example"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate: %d %s", rec.Code, rec.Body)
	}
	var issued dto.NodeEnrollmentToken
	if err := json.Unmarshal(rec.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	rec = rig.do(rig.session, http.MethodDelete, "/api/v1/node-enrollment", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body)
	}
	rec = rig.do("", http.MethodPost, "/api/v1/nodes/enroll", enrollBody(t, issued.Token, strings.Repeat("c", 32), "gpu-2"))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "unknown_token") {
		t.Fatalf("revoked token: %d %s", rec.Code, rec.Body)
	}
}
