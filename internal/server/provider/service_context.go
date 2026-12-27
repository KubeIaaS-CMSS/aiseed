package provider

import (
	"context"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func tenantIDFromContext(ctx context.Context) uint {
	principal, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return 0
	}
	return principal.TenantID
}

func (s *Service) providerForContext(ctx context.Context, providerID uint) (*store.Provider, error) {
	if tenantID := tenantIDFromContext(ctx); tenantID != 0 {
		return s.store.GetProviderForTenant(providerID, tenantID)
	}
	return s.store.GetProvider(providerID)
}
