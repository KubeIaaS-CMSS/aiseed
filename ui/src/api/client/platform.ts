import { localizedResponseError, sendJSON } from "../http";

// Keep the proof only for this request. The server binds it to the current
// session, target, action and reason and revalidates that session on use.
export async function platformRequest<T>(action: string, targetTenantID: number, reason: string, method: string, path: string, body?: unknown): Promise<T> {
  const { capability } = await sendJSON<{ capability: string }>("POST", "/api/v1/platform/capabilities", { action, target_tenant_id: targetTenantID, reason });
  const response = await fetch(path, {
    method, credentials: "include",
    headers: {
      "X-Aiseed-Platform-Capability": capability,
      "X-Aiseed-Access-Reason": reason,
      ...(body === undefined ? {} : { "Content-Type": "application/json" }),
    },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!response.ok) throw await localizedResponseError(response, `${path}: ${response.status}`);
  const text = await response.text();
  return text ? JSON.parse(text) as T : undefined as T;
}

export async function platformNodeRequest<T>(action: string, nodeUUID: string, reason: string, method: string, path: string, body?: unknown): Promise<T> {
  return platformResourceRequest<T>(action, { target_node_uuid: nodeUUID }, reason, method, path, body);
}

type PlatformResourceTarget = { target_upgrade_snapshot: string } | { target_upgrade_run_id: number; target_node_uuid?: string } | { target_node_uuid: string };

export async function platformResourceRequest<T>(action: string, target: PlatformResourceTarget, reason: string, method: string, path: string, body?: unknown): Promise<T> {
  const { capability } = await sendJSON<{ capability: string }>("POST", "/api/v1/platform/capabilities", { action, ...target, reason });
  const response = await fetch(path, {
    method, credentials: "include",
    headers: { "X-Aiseed-Platform-Capability": capability, ...(body === undefined ? {} : { "Content-Type": "application/json" }) },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!response.ok) throw await localizedResponseError(response, `${path}: ${response.status}`);
  const text = await response.text();
  return text ? JSON.parse(text) as T : undefined as T;
}
