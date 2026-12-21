import type { List } from "./http";

/** A platform API token: authenticates the management API and MCP as its user. */
export interface PlatformToken {
  id: number;
  name: string;
  prefix: string;
  scope: "read" | "write" | "reversible_write" | "all_write";
  created_at: string;
  expires_at: string | null;
  remaining_seconds?: number;
  expired?: boolean;
  last_used_at: string | null;
  renew_expiry?: ApiKeyExpiryPolicy & { requires_confirmation: boolean };
}

export interface ExpiringToken {
  kind: "inference" | "platform";
  name: string;
  prefix: string;
  remaining_seconds: number;
}

/** Whether the MCP service serves and how to reach it. */
export interface MCPStatus {
  enabled: boolean;
  path: string;
  protocol_version: string;
  tools: string[];
}

export interface ApiKeyExpiryPolicy {
  min_exclusive: string;
  max_inclusive: string;
}

export interface PlatformTokenList extends List<PlatformToken> {
 scopes?: PlatformToken["scope"][];
  expiry_policy?: ApiKeyExpiryPolicy;
}

export interface ApiKeyList extends List<ApiKey> {
  /** Omitted by servers that do not enforce inference token expiry. */
  expiry_policy?: ApiKeyExpiryPolicy;
  /** Whether the caller may set admission limits on created tokens. */
  create_admission?: boolean;
}

export interface ApiKey {
  /** Stable usage-analytics identifier; older servers omit it. */
  id?: number;
  /** Recorded owner; zero is a historical unassigned key. Older servers omit it. */
  user_id?: number;
  name: string;
  prefix: string;
  last_used?: string;
  created_at: string;
  /** When the key was revoked; a revoked key no longer authenticates. */
  revoked_at?: string;
  /** When the server paused new /v1 authentication for this key. */
  suspended_at?: string;
  /** Omitted on older servers; null denotes a token without a deadline. */
  expires_at?: string | null;
  remaining_seconds?: number;
  status?: "active" | "suspended" | "expired" | "revoked";
  actions?: {
    edit_scope: boolean;
    edit_priority: boolean;
    edit_admission?: boolean;
    revoke: boolean;
    suspend: boolean;
    resume: boolean;
    renew_expiry?: ApiKeyExpiryPolicy & { requires_confirmation: boolean };
  };
  /** The key may call every deployment; otherwise only `deployments`. */
  all_deployments: boolean;
  /** Empty when all_deployments, or when every granted deployment is gone. */
  deployments: ApiKeyDeployment[];
  /** The key's request priority binding (PUT /apikeys/{prefix}/priority). */
  priority: ApiKeyPriority;
  max_concurrent?: number;
  max_rpm?: number;
}

/**
 * An API key's request priority binding: the class its requests run at ("" is
 * the default class), the highest class a request may ask for ("" is its own
 * class), and how a request may choose (one of PriorityClasses.policies).
 */
export interface ApiKeyPriority {
  class: string;
  ceiling: string;
  policy: string;
}

/** A request priority class (GET /priority-classes): larger value is more important. */
export interface PriorityClass {
  name: string;
  display_name: string;
  description: string;
  value: number;
  builtin: boolean;
  default: boolean;
  /** Whether DELETE would take it: decided by the server (built in, the default, or named by a live key). */
  deletable: boolean;
  created_at: string;
}

/** GET /priority-classes: the classes, the bounds of a value and the key policies. */
export interface PriorityClasses {
  items: PriorityClass[];
  min_value: number;
  max_value: number;
  policies: string[];
  default_policy: string;
  /** The policies a ceiling applies to; a binding of another policy has none. */
  ceiling_policies: string[];
}

/** A deployment a restricted API key may call. */
export interface ApiKeyDeployment {
  id: number;
  name: string;
  served_name: string;
}

/** Which deployments an API key may call (POST /apikeys, PUT /apikeys/{prefix}/scope). */
export interface ApiKeyScope {
  all_deployments: boolean;
  deployment_ids: number[];
}
