package recovery

import (
	"context"
	"testing"

	"aiseed.ai/aiseed/internal/server/provision"
)

func TestRecoveryUsesEditedSavedServerURL(t *testing.T) {
	r, st, hub, fake := newRecoveryHarness(t)
	node := newOfflineNode(t, st, true)
	if err := st.SetNodeServerURL(node.UUID, "https://replacement.example/prefix"); err != nil {
		t.Fatal(err)
	}
	node, err := st.NodeByUUID(node.UUID)
	if err != nil {
		t.Fatal(err)
	}
	fake.probeResult = provision.ProbeResult{Reachable: true, AgentInstalled: false, Detail: "not-running"}
	fake.onInstall = func() { hub.online[node.UUID] = true }
	outcome, err := r.recoverNode(context.Background(), node, false)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Recovered || fake.installs != 1 || fake.installReq.ServerURL != "https://replacement.example/prefix" {
		t.Fatal("recovery did not reinstall using the edited saved URL")
	}
}
