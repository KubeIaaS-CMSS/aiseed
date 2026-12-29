package api

import (
	"aiseed.ai/aiseed/internal/server/auth"
	"github.com/go-chi/chi/v5"
)

// registerTenantManagementRoutes keeps the tenant and platform catalog
// surface together so the main router remains an assembly point.
func registerTenantManagementRoutes(r chi.Router, a *apiHandlers) {
	r.With(a.managementAuth).Get("/auth/tenants", a.tenants)
	r.With(a.managementAuth, sessionOnly).Post("/auth/tenant/switch", a.switchTenant)
	r.With(a.managementAuth, sessionOnly, a.managementAdmin).Post("/platform/capabilities", a.issuePlatformCapability)
	r.With(a.managementAuth, sessionOnly, a.managementAdmin, a.platformCapability(auth.PlatformTenantCatalog)).Get("/platform/tenants", a.listPlatformTenants)
	r.With(a.managementAuth, sessionOnly, a.managementAdmin, a.platformCapability(auth.PlatformTenantCreate)).Post("/platform/tenants", a.createPlatformTenant)
	r.With(a.managementAuth, sessionOnly, a.managementAdmin, a.platformCapability(auth.PlatformTenantStatus)).Patch("/platform/tenants/{tenant_id}", a.updatePlatformTenant)
	r.With(a.managementAuth, sessionOnly, a.managementAdmin, a.platformCapability(auth.PlatformTenantAccountsRead)).Get("/platform/tenants/{tenant_id}/local-accounts", a.listPlatformTenantLocalAccounts)
	r.With(a.managementAuth, sessionOnly, a.managementAdmin, a.platformCapability(auth.PlatformTenantAccountStatus)).Patch("/platform/tenants/{tenant_id}/local-accounts/{user_id}", a.updatePlatformTenantLocalAccount)
	r.With(a.managementAuth, sessionOnly, a.managementAdmin, a.platformCapability(auth.PlatformTenantGrants)).Put("/platform/tenants/{tenant_id}/grants", a.putPlatformTenantGrant)
	r.With(a.managementAuth, sessionOnly, a.managementAdmin, a.platformCapability(auth.PlatformTenantAudit)).Get("/platform/audit", a.listPlatformAudit)
	r.With(a.managementAuth, sessionOnly, a.managementAdmin, a.platformCapability(auth.PlatformDeploymentForceStop)).Post("/platform/tenants/{tenant_id}/deployments/{id}/force-stop", a.forceStopPlatformDeployment)
	r.With(a.managementAuth, sessionOnly, a.managementAdmin, a.platformCapability(auth.PlatformDeploymentResume)).Post("/platform/tenants/{tenant_id}/deployments/{id}/resume-scheduling", a.resumePlatformDeployment)
	r.With(a.managementAuth, sessionOnly, a.managementAdmin, a.platformCapability(auth.PlatformPeerTransferRead)).Get("/platform/peer-transfers", a.peerTransferSnapshot)
	r.With(a.managementAuth, sessionOnly, a.managementAdmin).Get("/platform/nodes/{uuid}/host-terminal", a.platformHostTerminal)
}
