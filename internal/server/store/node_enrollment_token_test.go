package store

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/bus"
)

func openNodeEnrollStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open("", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestSharedEnrollmentCreatesOneNodePerUUID(t *testing.T) {
	st := openNodeEnrollStore(t)
	token, status, err := st.RotateNodeEnrollment()
	if err != nil {
		t.Fatal(err)
	}
	if !status.Enabled || status.TokenPrefix != token[:8] || strings.Contains(status.TokenPrefix, token) {
		t.Fatalf("status = %+v, want only the prefix of %q", status, token)
	}
	uuid := strings.Repeat("a", 32)
	first, err := st.EnrollNode(token, uuid, "gpu-1", "https://gw.example", "")
	if err != nil {
		t.Fatal(err)
	}
	if first.UUID != uuid || first.Token == "" || first.State != NodeStateConnecting || first.ServerURL != "https://gw.example" {
		t.Fatalf("enrolled node = %+v", first)
	}
	if _, err := st.NodeByTokenHash(HashToken(first.Token)); err != nil {
		t.Fatalf("node token does not authenticate: %v", err)
	}
	// A UUID the server already knows gets no credential back, not even the
	// one it already has: the shared token must not be able to mint a node
	// token for a node whose UUID any signed-in user can read.
	again, err := st.EnrollNode(token, uuid, "gpu-1-renamed", "https://gw.example", "")
	if !errors.Is(err, ErrNodeAlreadyEnrolled) || again != nil {
		t.Fatalf("re-enroll = %+v, err=%v, want already enrolled and no node", again, err)
	}
	stored, err := st.NodeByUUID(uuid)
	if err != nil || stored.Token != first.Token || stored.Name != first.Name {
		t.Fatalf("stored node after the refused re-enroll = %+v, err=%v", stored, err)
	}
	second, err := st.EnrollNode(token, strings.Repeat("b", 32), "gpu-2", "https://gw.example", "")
	if err != nil || second.UUID == first.UUID || second.Token == first.Token {
		t.Fatalf("second node = %+v, err=%v, want a distinct identity", second, err)
	}
}

func TestSharedEnrollmentTokenRotationAndRevocation(t *testing.T) {
	st := openNodeEnrollStore(t)
	old, _, err := st.RotateNodeEnrollment()
	if err != nil {
		t.Fatal(err)
	}
	uuid := strings.Repeat("c", 32)
	node, err := st.EnrollNode(old, uuid, "gpu-1", "https://gw.example", "")
	if err != nil {
		t.Fatal(err)
	}
	current, _, err := st.RotateNodeEnrollment()
	if err != nil {
		t.Fatal(err)
	}
	if current == old {
		t.Fatal("rotation kept the old token")
	}
	if _, err := st.EnrollNode(old, strings.Repeat("d", 32), "gpu-2", "https://gw.example", ""); !errors.Is(err, ErrNodeEnrollTokenInvalid) {
		t.Fatalf("old token enrolled a new node: %v", err)
	}
	// The old shared token fails every request alike, whoever sends it.
	if _, err := st.EnrollNode(old, uuid, "gpu-1", "https://gw.example", ""); !errors.Is(err, ErrNodeEnrollTokenInvalid) {
		t.Fatalf("old token re-enrolled an existing node: %v", err)
	}
	// The current token is accepted, and still refuses to hand out the
	// credential of a node that already exists.
	if _, err := st.EnrollNode(current, uuid, "gpu-1", "https://gw.example", ""); !errors.Is(err, ErrNodeAlreadyEnrolled) {
		t.Fatalf("new token re-enrolled an existing node: %v", err)
	}
	if stored, err := st.NodeByUUID(uuid); err != nil || stored.Token != node.Token {
		t.Fatalf("node after the refused re-enroll = %+v, err=%v", stored, err)
	}
	if err := st.RevokeNodeEnrollment(); err != nil {
		t.Fatal(err)
	}
	status, err := st.NodeEnrollmentStatus()
	if err != nil || status.Enabled {
		t.Fatalf("status after revoke = %+v, err=%v", status, err)
	}
	if _, err := st.EnrollNode(current, strings.Repeat("e", 32), "gpu-3", "https://gw.example", ""); !errors.Is(err, ErrNodeEnrollTokenInvalid) {
		t.Fatalf("revoked token enrolled a node: %v", err)
	}
}

// Two hosts sharing a state directory (a copied one) can pass the UUID check
// in the same instant and race the insert; the loser must be told the same
// "already enrolled" the winner's twin gets, not a raw database error.
func TestSharedEnrollmentDuplicateInsertIsAlreadyEnrolled(t *testing.T) {
	st := openNodeEnrollStore(t)
	token, _, err := st.RotateNodeEnrollment()
	if err != nil {
		t.Fatal(err)
	}
	uuid := strings.Repeat("f", 32)
	err = st.db.Transaction(func(tx *gorm.DB) error {
		// Hold the insert path open with the row absent, like the winner
		// of the race would leave it, then insert outside the check.
		node := Node{UUID: uuid, Name: "gpu-1", Token: "dup-tok", TokenHash: HashToken("dup-tok"), State: NodeStateConnecting, ConnectMode: "agent_dial", ServerURL: "https://gw.example"}
		return tx.Create(&node).Error
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EnrollNode(token, uuid, "gpu-1", "https://gw.example", ""); !errors.Is(err, ErrNodeAlreadyEnrolled) {
		t.Fatalf("racing insert returned %v, want ErrNodeAlreadyEnrolled", err)
	}
}

func TestSharedEnrollmentValidatesItsInputs(t *testing.T) {
	st := openNodeEnrollStore(t)
	token, _, err := st.RotateNodeEnrollment()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ uuid, name string }{
		{"", "gpu-1"}, {"not-a-uuid", "gpu-1"}, {strings.Repeat("a", 32), ""},
		{strings.Repeat("a", 32), "bad\x00name"}, {strings.Repeat("a", 32), "\xff\xfe"},
	} {
		if _, err := st.EnrollNode(token, tc.uuid, tc.name, "https://gw.example", ""); !errors.Is(err, ErrNodeEnrollInvalid) {
			t.Fatalf("EnrollNode(%q, %q) = %v, want invalid", tc.uuid, tc.name, err)
		}
	}
	if _, err := st.EnrollNode(token, strings.Repeat("a", 32), "gpu-1", "", ""); err == nil {
		t.Fatal("an empty server URL was accepted")
	}
}

// ADR 0088 decision 5's exception: a node's own machine takes its credential
// back through the shared token. The machine's system UUID is the only proof
// the server answers to, and everything else about an existing node keeps
// the refusal.
func TestSharedEnrollmentMachineProofRecovery(t *testing.T) {
	const machine = "4c4c4544-0042-3510-8051-b4c04f4e3432"
	st := openNodeEnrollStore(t)
	token, _, err := st.RotateNodeEnrollment()
	if err != nil {
		t.Fatal(err)
	}
	uuid := strings.Repeat("a", 32)
	if _, err := st.EnrollNode(token, uuid, "gpu-1", "https://gw.example", machine); err != nil {
		t.Fatal(err)
	}
	stored, err := st.NodeByUUID(uuid)
	if err != nil || stored.HostSystemUUID != machine {
		t.Fatalf("the enrolled node's machine = %q, err=%v, want it recorded", stored.HostSystemUUID, err)
	}

	// The same machine with its credential revoked on the row (an
	// administrator regenerated the token) takes the same node back.
	stored.Token = "legacy-" + HashToken("regenerated")
	stored.TokenHash = HashToken("regenerated")
	if err := st.db.Save(stored).Error; err != nil {
		t.Fatal(err)
	}
	back, err := st.EnrollNode(token, uuid, "gpu-1", "https://gw.example", machine)
	if err != nil {
		t.Fatalf("the machine itself was refused: %v", err)
	}
	if back.UUID != uuid || back.Token == "" || back.Token == "legacy-"+HashToken("regenerated") {
		t.Fatalf("recovered credential = %+v", back)
	}
	if row, err := st.NodeByUUID(uuid); err != nil || row.TokenHash != HashToken(back.Token) {
		t.Fatalf("the row does not hold the reissued token: %+v %v", row, err)
	}

	// Another machine's proof, a missing proof, and a node that never
	// reported one keep the refusal: the shared token stays a token of
	// admission, not a master key over existing nodes.
	for i, tc := range []struct {
		name   string
		proof  string
		rowHas string
	}{
		{"another machine", "11111111-2222-3333-4444-555555555555", machine},
		{"no proof", "", machine},
		{"node without a recorded machine", machine, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := Node{UUID: strings.Repeat(string(rune('b'+i)), 32), Name: "gpu-2", Token: fmt.Sprintf("other-tok-%d", i), TokenHash: HashToken(fmt.Sprintf("other-tok-%d", i)), State: NodeStateConnecting, ConnectMode: "agent_dial", ServerURL: "https://gw.example", HostSystemUUID: tc.rowHas}
			if err := st.db.Create(&other).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := st.EnrollNode(token, other.UUID, "gpu-2", "https://gw.example", tc.proof); !errors.Is(err, ErrNodeAlreadyEnrolled) {
				t.Fatalf("recovery accepted = %v, want refusal", err)
			}
			if row, err := st.NodeByUUID(other.UUID); err != nil || row.Token != fmt.Sprintf("other-tok-%d", i) {
				t.Fatalf("a refusal changed the node's token: %+v %v", row, err)
			}
		})
	}
}
