package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func monitorTenantContext(ctx context.Context) context.Context {
	return auth.WithPrincipal(ctx, auth.Principal{TenantID: 1})
}
func grantMonitorNode(t *testing.T, st *store.Store, node *store.Node) {
	t.Helper()
	if _, err := st.GrantTenantResource(appDefaultTenantID(t, st), node.ID, 0, store.ResourceTypeNode, []string{store.GrantActionRead}, time.Time{}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestMonitorTenantCacheHonorsRevocation(t *testing.T) {
	fx := buildMonitorFixture(t)
	svc := newMonitorAPIService(fx.st, fx.ts, func() time.Time { return fx.now }, nil, nil, nil)
	ctx := monitorTenantContext(t.Context())
	const metric = "aiseed_gpu_memory_used_bytes"
	if _, err := svc.Overview(t.Context(), time.Hour); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Errorf("overview missing tenant: %v", err)
	}
	if _, err := svc.Deployment(t.Context(), fx.dep.ID, time.Hour); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Errorf("deployment missing tenant: %v", err)
	}
	if _, err := svc.Series(t.Context(), metric, "node", "avg", time.Hour, time.Minute); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Errorf("series missing tenant: %v", err)
	}
	for _, before := range []bool{true, false} {
		if !before {
			if err := fx.st.RevokeTenantResource(1, fx.node.ID, store.ResourceTypeNode); err != nil {
				t.Fatal(err)
			}
		}
		series, err := svc.Series(ctx, metric, "node", "avg", time.Hour, time.Minute)
		if err != nil || (len(series) > 0) != before {
			t.Errorf("series before=%t got=%+v err=%v", before, series, err)
		}
		overview, err := svc.Overview(ctx, time.Hour)
		if err != nil || (len(overview.VRAMByNode) > 0) != before {
			t.Errorf("overview before=%t nodes=%+v err=%v", before, overview.VRAMByNode, err)
		}
	}
}
