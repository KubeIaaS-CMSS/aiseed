import { getJSON, sendJSON } from "../http";
import type { AuthUser, TenantMembershipList } from "../auth";

export const authApi = {
  me: () => getJSON<AuthUser>("/api/v1/auth/me"),
  tenants: () => getJSON<TenantMembershipList>("/api/v1/auth/tenants"),
  switchTenant: (tenantID: number) => sendJSON<{ token: string; tenant_id: number; membership_version: number; role: string }>("POST", "/api/v1/auth/tenant/switch", { tenant_id: tenantID }),
  /** Replaces the signed-in user's password and ends all of their sessions. */
  changePassword: (currentPassword: string, newPassword: string) =>
    sendJSON<{ status: string }>("POST", "/api/v1/auth/password", { current_password: currentPassword, new_password: newPassword }),
};
