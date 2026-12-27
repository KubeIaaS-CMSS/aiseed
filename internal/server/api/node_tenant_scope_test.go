package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestNodeForRequestRequiresTenantGrant(t *testing.T) {
	st, err := store.Open("file:node-tenant-scope?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	tenant, err := st.DefaultTenant()
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateTenant("node-scope-other", "Other", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	node, _, err := st.CreateNodePending("node-scope", "agent_dial")
	if err != nil {
		t.Fatal(err)
	}
	h := &apiHandlers{d: Deps{Store: st}}
	foreign := auth.WithPrincipal(context.Background(), auth.Principal{TenantID: other.ID})
	if _, err := h.nodeForContext(foreign, node.UUID, store.GrantActionRead); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign node lookup error=%v, want not found", err)
	}
	if _, err := st.GrantTenantResource(tenant.ID, node.ID, 0, store.ResourceTypeNode, []string{store.GrantActionRead}, time.Time{}, nil); err != nil {
		t.Fatal(err)
	}
	own := auth.WithPrincipal(context.Background(), auth.Principal{TenantID: tenant.ID})
	if got, err := h.nodeForContext(own, node.UUID, store.GrantActionRead); err != nil || got.ID != node.ID {
		t.Fatalf("granted node lookup=(%v,%v), want node", got, err)
	}
}
