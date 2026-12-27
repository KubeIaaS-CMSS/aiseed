package api

import (
	"context"

	"aiseed.ai/aiseed/internal/server/deployment"
	"aiseed.ai/aiseed/internal/server/store"
)

type platformInventoryContextKey struct{}

func withPlatformInventoryContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, platformInventoryContextKey{}, true)
}

func isPlatformInventoryContext(ctx context.Context) bool {
	v, _ := ctx.Value(platformInventoryContextKey{}).(bool)
	return v
}

// listRows is every deployment and instance with what they join against: the
// server's shared snapshot (Deps.Lists) when it has one, read for this request
// otherwise. The deployments and instances are the caller's own copies; the
// rows are shared and read-only, and a page reads its progress again with
// ListRows.Fresh.
func (a *apiHandlers) listRowsForContext(ctx context.Context) (*deployment.ListRows, []store.Deployment, []store.Instance, error) {
	tenantID := requestTenantID(ctx)
	if isPlatformInventoryContext(ctx) {
		rows, err := deployment.ReadListRowsWithConnections(a.d.Store, a.d.Preparation, a.d.Online)
		if err != nil {
			return nil, nil, nil, err
		}
		return rows, rows.Deployments(), rows.AllInstances(), nil
	}
	if tenantID == 0 {
		return nil, nil, nil, store.ErrTenantContextRequired
	}
	if a.d.Lists != nil {
		rows, err := a.d.Lists.Rows()
		if err != nil {
			return nil, nil, nil, err
		}
		rows = rows.ForTenant(tenantID)
		return rows, rows.Deployments(), rows.AllInstances(), nil
	}
	rows, err := deployment.ReadListRowsWithConnections(a.d.Store, a.d.Preparation, a.d.Online)
	if err != nil {
		return nil, nil, nil, err
	}
	rows = rows.ForTenant(tenantID)
	return rows, rows.Deployments(), rows.AllInstances(), nil
}

// deploymentIDsOf are the ids of deps.
func deploymentIDsOf(deps []*store.Deployment) []uint {
	ids := make([]uint, 0, len(deps))
	for _, d := range deps {
		ids = append(ids, d.ID)
	}
	return ids
}
