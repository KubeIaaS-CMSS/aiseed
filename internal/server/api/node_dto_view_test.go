package api

import (
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/store"
)

// toNodeDTO is n's API view with no scheduling holder registered, as the
// wire tests that predate holders build it.
func toNodeDTO(n *store.Node) dto.Node { return nodeDTO(n, false, store.NodeHold{}) }

// The node list states an identity conflict while it lasts: two agents sharing
// one node replace each other's session, so the name and hostname it shows keep
// changing, and the view names the other host that took it. A record past the
// window is dropped from the view, so nothing has to clear it.
func TestNodeViewShowsAFreshIdentityConflictOnly(t *testing.T) {
	fresh := time.Now().Add(-time.Minute).UTC()
	node := &store.Node{UUID: "n1", Name: "ai-ebm-6", DuplicateHost: "ai-ebm-2", DuplicateSeenAt: &fresh}
	if view := toNodeDTO(node); view.DuplicateHost != "ai-ebm-2" || view.DuplicateSeenAt == nil {
		t.Fatalf("fresh conflict = %q at %v", view.DuplicateHost, view.DuplicateSeenAt)
	}
	stale := time.Now().Add(-nodeDuplicateIdentityTTL - time.Minute).UTC()
	node.DuplicateSeenAt = &stale
	if view := toNodeDTO(node); view.DuplicateHost != "" || view.DuplicateSeenAt != nil {
		t.Fatalf("a conflict past its window is still shown: %q", view.DuplicateHost)
	}
}
