package deployment

import (
	"context"

	"aiseed.ai/aiseed/internal/server/store"
)

// nodeWithGPUsForTenant is the single deployment read boundary for a named
// node. It applies the active tenant's node grant and any narrower GPU grant,
// while preserving tenantID=0 for legacy direct callers and internal workers.
func (s *Service) nodeWithGPUsForTenant(ctx context.Context, uuid string) (*store.Node, error) {
	return s.d.Store.NodeWithGPUsForTenant(uuid, s.tenantID(ctx), store.GrantActionUse)
}
