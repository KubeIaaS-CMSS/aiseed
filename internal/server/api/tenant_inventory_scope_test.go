package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/store"
)

func TestTenantScopedInventoryReadersRejectMissingContext(t *testing.T) {
	h := &apiHandlers{}
	if _, err := h.buildGPUInventoryForContext(context.Background()); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Fatalf("GPU inventory without tenant = %v, want tenant context error", err)
	}
	if _, err := h.buildOverviewContext(context.Background(), time.Now().UTC()); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Fatalf("scheduling overview without tenant = %v, want tenant context error", err)
	}
	if _, err := h.probeNode(0, "", &store.Storage{}, nil); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Fatalf("storage probe without tenant = %v, want tenant context error", err)
	}
}
