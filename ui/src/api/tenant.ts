export interface TenantManagement {
  tenant_id: number;
  members: boolean;
  create_local_accounts: boolean;
  manage_invitations: boolean;
  accept_invitations: boolean;
  quotas: boolean;
  grants: boolean;
  audit: boolean;
  platform: boolean;
  roles: string[];
  member_statuses: string[];
  platform_statuses: string[];
}

export interface TenantInvitation {
  id: number;
  tenant_id: number;
  recipient_user_id: number;
  role: string;
  expires_at: string;
}

export interface TenantInvitationPage {
  items: TenantInvitation[];
  next_after?: number;
}

export interface TenantMember {
  user_id: number;
  username: string;
  role: string;
  status: string;
  version: number;
  created_at: string;
}

export interface TenantQuota {
  dimension: string;
  limit: number;
  reserved: number;
  running: number;
}

export interface TenantGrant {
  allowed_actions: string[];
  id: number;
  tenant_id: number;
  resource_type: string;
  resource_id: number;
  actions: { read: boolean; use: boolean; manage: boolean; terminal: boolean };
  status: string;
  valid_from: string;
  valid_until?: string;
  created_by: number;
  version: number;
  created_at: string;
  updated_at: string;
}

export interface PlatformTenant {
  id: number;
  slug: string;
  name: string;
  status: string;
  created_at: string;
  updated_at: string;
}

export interface PlatformLocalAccount {
  user_id: number;
  username: string;
  status: string;
}

export interface PlatformLocalAccountsPage {
  items: PlatformLocalAccount[];
  next_after?: number;
  statuses: string[];
}

export interface AuditEvent {
  id: number;
  tenant_id: number;
  actor_tenant_id?: number;
  target_tenant_id?: number;
  actor_user_id?: number;
  principal_kind?: string;
  action: string;
  resource_type?: string;
  resource_id?: string;
  result_code: string;
  correlation_id?: string;
  reason?: string;
  details?: string;
  integrity_hash?: string;
  created_at: string;
}
