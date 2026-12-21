import { getJSON, sendJSON } from "../http";
import type { ApiKey, ApiKeyList, ApiKeyPriority, ApiKeyScope, MCPStatus, PlatformToken, PlatformTokenList, PriorityClass, PriorityClasses } from "../apikeys";

export const apikeysApi = {
  apiKeys: (expiry?: string) => getJSON<ApiKeyList>(`/api/v1/apikeys${expiry ? `?expiry=${encodeURIComponent(expiry)}` : ""}`),
  createApiKey: (name: string, scope?: ApiKeyScope, expiresAt?: string, admission?: { max_concurrent: number; max_rpm: number }) =>
    sendJSON<{ key: string; name: string }>("POST", "/api/v1/apikeys", { name, ...scope, expires_at: expiresAt, ...admission }),
  setApiKeyScope: (prefix: string, scope: ApiKeyScope) =>
    sendJSON<ApiKey>("PUT", `/api/v1/apikeys/${prefix}/scope`, scope),
  renewApiKey: (prefix: string, expiresAt: string, confirmExpired: boolean) =>
    sendJSON<void>("PUT", `/api/v1/apikeys/${prefix}/expiry`, { expires_at: expiresAt, confirm_expired: confirmExpired }),
  setApiKeySuspension: (prefix: string, suspended: boolean) =>
    sendJSON<void>("PUT", `/api/v1/apikeys/${prefix}/suspension`, { suspended }),
  revokeApiKey: (prefix: string) =>
    sendJSON<void>("DELETE", `/api/v1/apikeys/${prefix}`),
  setApiKeyPriority: (prefix: string, priority: ApiKeyPriority) =>
    sendJSON<ApiKey>("PUT", `/api/v1/apikeys/${prefix}/priority`, priority),
  setApiKeyAdmission: (prefix: string, maxConcurrent: number, maxRPM: number) =>
    sendJSON<void>("PUT", `/api/v1/apikeys/${prefix}/admission`, { max_concurrent: maxConcurrent, max_rpm: maxRPM }),
  priorityClasses: () => getJSON<PriorityClasses>("/api/v1/priority-classes"),
  createPriorityClass: (body: { name: string; display_name: string; description: string; value: number }) =>
    sendJSON<PriorityClass>("POST", "/api/v1/priority-classes", body),
  updatePriorityClass: (name: string, body: { display_name?: string; description?: string; value?: number }) =>
    sendJSON<PriorityClass>("PUT", `/api/v1/priority-classes/${encodeURIComponent(name)}`, body),
  deletePriorityClass: (name: string) =>
    sendJSON<void>("DELETE", `/api/v1/priority-classes/${encodeURIComponent(name)}`),
  setDefaultPriorityClass: (name: string) =>
    sendJSON<PriorityClasses>("PUT", `/api/v1/priority-classes/${encodeURIComponent(name)}/default`),
  platformTokens: (expiry?: string) => getJSON<PlatformTokenList>(`/api/v1/platform-tokens${expiry ? `?expiry=${encodeURIComponent(expiry)}` : ""}`),
  createPlatformToken: (body: { name: string; scope: PlatformToken["scope"]; expires_at?: string }) =>
    sendJSON<{ token: string; item: PlatformToken }>("POST", "/api/v1/platform-tokens", body),
  deletePlatformToken: (id: number) => sendJSON<void>("DELETE", `/api/v1/platform-tokens/${id}`),
  renewPlatformToken: (id: number, expiresAt: string, confirmExpired: boolean) =>
    sendJSON<void>("PUT", `/api/v1/platform-tokens/${id}/expiry`, { expires_at: expiresAt, confirm_expired: confirmExpired }),
  mcpStatus: () => getJSON<MCPStatus>("/api/v1/mcp/status"),
  putMCPSettings: (enabled: boolean) => sendJSON<MCPStatus>("PUT", "/api/v1/mcp/settings", { enabled }),
};
