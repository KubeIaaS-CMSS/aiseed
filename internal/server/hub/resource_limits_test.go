package hub

import (
	"encoding/json"
	"slices"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
)

// What a hello says about container limits lives on the session the way caps
// do (ADR 0095): the capability when the agent can enforce them,
// its reason code when it cannot. Nothing is stored, and a node without a
// session says nothing.
func TestHubKeepsWhyAnAgentCannotEnforceLimits(t *testing.T) {
	h := newTestHub(t)
	if got := h.ResourceLimitsUnavailable("no-such-node"); got != "" {
		t.Fatalf("an unconnected node says %q", got)
	}
	for _, hello := range []proto.Hello{
		{Caps: []string{proto.CapManagedDirs}, ResourceLimitsUnavailable: proto.ErrorResourceLimitsCgroupUnavailable},
		{Caps: []string{proto.CapManagedDirs, proto.CapLaunchResourceLimits}},
	} {
		n, token, err := h.store.CreateNodePending("limits-" + hello.ResourceLimitsUnavailable)
		if err != nil {
			t.Fatal(err)
		}
		hello.ProtoMin, hello.ProtoMax, hello.NodeToken, hello.Version = 1, 1, token, "v1"
		if _, _, err := helloHandshakePeer(t, h, "", hello); err != nil {
			t.Fatal(err)
		}
		if got := h.ResourceLimitsUnavailable(n.UUID); got != hello.ResourceLimitsUnavailable {
			t.Fatalf("reason = %q, want %q", got, hello.ResourceLimitsUnavailable)
		}
		if enforces := slices.Contains(h.NodeCaps(n.UUID), proto.CapLaunchResourceLimits); enforces != (hello.ResourceLimitsUnavailable == "") {
			t.Fatalf("caps = %v", h.NodeCaps(n.UUID))
		}
	}
}

// A connected legacy hello without caps, or stating an empty array, is a
// known empty set. Only a node with no session has unknown capabilities.
func TestLegacyHelloHasKnownEmptyCapabilities(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		h := newTestHub(t)
		node, token, err := h.store.CreateNodePending("legacy")
		if err != nil {
			t.Fatal(err)
		}
		raw := mustJSON(t, proto.Hello{ProtoMin: 1, ProtoMax: 1, NodeToken: token, Version: "v1"})
		if explicit {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			fields["caps"] = json.RawMessage(`[]`)
			raw = mustJSON(t, fields)
		}
		if _, _, err := helloHandshakeRawPeer(t, h, "", raw); err != nil {
			t.Fatal(err)
		}
		caps := h.NodeCaps(node.UUID)
		if caps == nil || len(caps) != 0 {
			t.Fatalf("explicit=%v online caps=%#v", explicit, caps)
		}
		if h.NodeCaps("offline") != nil {
			t.Fatal("offline capabilities are known")
		}
	}
}
