import { getJSON, sendJSON, type List } from "../http";
import type { TenantMembership } from "../auth";
import type { AuditEvent, PlatformLocalAccountsPage, PlatformTenant, TenantGrant, TenantInvitation, TenantInvitationPage, TenantManagement, TenantMember, TenantQuota } from "../tenant";
import { platformRequest } from "./platform";

export const tenantApi = {
  tenantManagement: () => getJSON<TenantManagement>("/api/v1/tenant/management"),
  tenantMembers: () => getJSON<List<TenantMember>>("/api/v1/tenant/members"),
  createTenantLocalAccount: (username: string, password: string, role: string) => sendJSON<TenantMember>("POST", "/api/v1/tenant/local-accounts", { username, password, role }),
  tenantInvitations: (after?: number, signal?: AbortSignal) => getJSON<TenantInvitationPage>(`/api/v1/tenant/invitations${after === undefined ? "" : `?after=${after}`}`, signal),
  issueTenantInvitation: (recipientUserID: number, role: string, signal?: AbortSignal) => sendJSON<TenantInvitation & { code: string }>("POST", "/api/v1/tenant/invitations", { recipient_user_id: recipientUserID, role }, signal),
  revokeTenantInvitation: (id: number, signal?: AbortSignal) => sendJSON<void>("DELETE", `/api/v1/tenant/invitations/${id}`, undefined, signal),
  acceptTenantInvitation: (code: string, signal?: AbortSignal) => sendJSON<TenantMembership>("POST", "/api/v1/tenant/invitations/accept", { code }, signal),
  updateTenantMember: (userID: number, role: string, status: string) => sendJSON<TenantMember>("PATCH", `/api/v1/tenant/members/${userID}`, { role, status }),
  tenantQuotas: () => getJSON<List<TenantQuota>>("/api/v1/tenant/quotas"),
  setTenantQuota: (dimension: string, limit: number) => sendJSON<TenantQuota>("PUT", "/api/v1/tenant/quotas", { dimension, limit }),
  tenantGrants: (resourceType?: string) => getJSON<List<TenantGrant>>(`/api/v1/tenant/grants${resourceType ? `?resource_type=${encodeURIComponent(resourceType)}` : ""}`),
  putTenantGrant: (resourceType: string, resourceID: number, actions: string[]) => sendJSON<TenantGrant>("PUT", "/api/v1/tenant/grants", { resource_type: resourceType, resource_id: resourceID, actions }),
  revokeTenantGrant: (resourceType: string, resourceID: number) => sendJSON<void>("DELETE", `/api/v1/tenant/grants/${resourceID}?resource_type=${encodeURIComponent(resourceType)}`),
  previewTenantGrantRevocation: (resourceType: string, resourceID: number, signal?: AbortSignal) => getJSON<{ deployments: { id: number; name: string }[]; instances: number }>(`/api/v1/tenant/grants/${resourceID}/revocation-preview?resource_type=${encodeURIComponent(resourceType)}`, signal),
  platformTenants: (reason: string) => platformRequest<List<PlatformTenant>>("tenant.catalog.read", 0, reason, "GET", "/api/v1/platform/tenants"),
  createPlatformTenant: (slug: string, name: string, reason: string, ownerUserID?: number) => platformRequest<PlatformTenant>("tenant.create", 0, reason, "POST", "/api/v1/platform/tenants", { slug, name, owner_user_id: ownerUserID ?? 0 }),
  updatePlatformTenant: (tenantID: number, status: string, reason: string) => platformRequest<{ tenant_id: number; status: string }>("tenant.status.write", tenantID, reason, "PATCH", `/api/v1/platform/tenants/${tenantID}`, { status }),
  platformLocalAccounts: (tenantID: number, reason: string, after?: number) => platformRequest<PlatformLocalAccountsPage>("tenant.accounts.read", tenantID, reason, "GET", `/api/v1/platform/tenants/${tenantID}/local-accounts${after === undefined ? "" : `?after=${after}`}`),
  updatePlatformLocalAccount: (tenantID: number, userID: number, status: string, reason: string) => platformRequest<void>("tenant.accounts.status.write", tenantID, reason, "PATCH", `/api/v1/platform/tenants/${tenantID}/local-accounts/${userID}`, { status }),
  grantPlatformTenantResource: (tenantID: number, resourceType: string, resourceID: number, actions: string[], reason: string) => platformRequest<TenantGrant>("tenant.grants.write", tenantID, reason, "PUT", `/api/v1/platform/tenants/${tenantID}/grants`, { resource_type: resourceType, resource_id: resourceID, actions }),
  tenantAudit: (limit = 100) => getJSON<List<AuditEvent>>(`/api/v1/tenant/audit?limit=${limit}`),
  platformAudit: (tenantID: number, reason: string, limit = 100) => platformRequest<List<AuditEvent>>("tenant.audit.read", tenantID, reason, "GET", `/api/v1/platform/audit?target_tenant_id=${tenantID}&limit=${limit}`),
};
