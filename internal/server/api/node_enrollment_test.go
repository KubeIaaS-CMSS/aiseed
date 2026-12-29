package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func nodeEnrollmentMutation(t *testing.T, rig *tokenRig, method, body string) *httptest.ResponseRecorder {
	t.Helper()
	const reason = "manage node enrollment credential"
	capability := platformTestCapability(t, rig.h, rig.session, auth.PlatformNodeEnrollmentWrite, 0, reason)
	return platformTestRequest(rig.h, rig.session, capability, method, "/api/v1/node-enrollment", body, reason)
}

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
	rec := nodeEnrollmentMutation(t, rig, http.MethodPost, `{"server_url":"https://gw.example"}`)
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
	var audit []store.AuditEvent
	if err := rig.st.DB().Where("action IN ?", []string{"platform.node.enrollment.write", "platform.node.enrollment.write.result"}).Order("id").Find(&audit).Error; err != nil {
		t.Fatal(err)
	}
	if len(audit) != 2 || audit[0].ResultCode != "REQUESTED" || audit[1].ResultCode != "OK" || audit[0].Reason == "" || audit[0].CorrelationID == "" {
		t.Fatalf("node enrollment audit = %+v", audit)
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
	rec = nodeEnrollmentMutation(t, rig, http.MethodPost, `{"server_url":"https://gw.example"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate: %d %s", rec.Code, rec.Body)
	}
	var issued dto.NodeEnrollmentToken
	if err := json.Unmarshal(rec.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	rec = nodeEnrollmentMutation(t, rig, http.MethodDelete, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body)
	}
	rec = rig.do("", http.MethodPost, "/api/v1/nodes/enroll", enrollBody(t, issued.Token, strings.Repeat("c", 32), "gpu-2"))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "unknown_token") {
		t.Fatalf("revoked token: %d %s", rec.Code, rec.Body)
	}
}

// ADR 0088 decision 5's exception over the wire: the machine's proof reissues
// the credential to the host that earned it, nothing else does, and the proof
// itself never travels back out.
func TestNodeEnrollmentMachineProofRecovery(t *testing.T) {
	const machine = "4c4c4544-0042-3510-8051-b4c04f4e3432"
	rig := newTokenRig(t)
	rec := nodeEnrollmentMutation(t, rig, http.MethodPost, `{"server_url":"https://gw.example"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate: %d %s", rec.Code, rec.Body)
	}
	var issued dto.NodeEnrollmentToken
	if err := json.Unmarshal(rec.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	proofBody := func(uuid, proof string) string {
		raw, err := json.Marshal(map[string]string{
			"token": issued.Token, "node_uuid": uuid, "name": "gpu-1", "server_url": "https://gw.example",
			"host_system_uuid": proof,
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	uuid := strings.Repeat("d", 32)
	rec = rig.do("", http.MethodPost, "/api/v1/nodes/enroll", proofBody(uuid, machine))
	if rec.Code != http.StatusOK {
		t.Fatalf("enroll: %d %s", rec.Code, rec.Body)
	}
	var enrolled dto.NodeEnrollResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &enrolled); err != nil {
		t.Fatal(err)
	}
	node, err := rig.st.NodeByUUID(uuid)
	if err != nil || node.HostSystemUUID != machine {
		t.Fatalf("the machine was not recorded on the node: %+v %v", node, err)
	}
	// The row's credential is revoked (an administrator regenerated the
	// token); the machine itself takes the node back with the proof.
	if _, _, err := rig.st.RegenerateNodeToken(uuid); err != nil {
		t.Fatal(err)
	}
	rec = rig.do("", http.MethodPost, "/api/v1/nodes/enroll", proofBody(uuid, machine))
	if rec.Code != http.StatusOK {
		t.Fatalf("the machine's recovery was refused: %d %s", rec.Code, rec.Body)
	}
	if rec.Body.String() == enrolled.NodeToken || strings.Contains(rec.Body.String(), "regenerated") {
		t.Fatalf("the recovery answered with the wrong credential: %s", rec.Body)
	}
	// The proof never travels back, and another machine's proof changes
	// nothing.
	if strings.Contains(rec.Body.String(), machine) {
		t.Fatalf("the response carried the machine proof: %s", rec.Body)
	}
	rec = rig.do("", http.MethodPost, "/api/v1/nodes/enroll", proofBody(uuid, "11111111-2222-3333-4444-555555555555"))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "already_enrolled") {
		t.Fatalf("another machine's proof: %d %s", rec.Code, rec.Body)
	}
}
