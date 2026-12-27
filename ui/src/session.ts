export type SessionChange = "expired" | "authenticated";

const storageKey = "aiseed.session";
// Tenant changes replace the management session on the server. Keep a
// browser-local generation so long-lived transports (notably SharedWorker SSE)
// cannot be reused across tenant scopes during a page reload.
const tenantStorageKey = "aiseed.tenant";
const tenantListeners = new Set<(remote: boolean) => void>();

function onTenantStorage(event: StorageEvent) {
  if (event.key === tenantStorageKey && event.newValue) {
    for (const listener of [...tenantListeners]) listener(true);
  }
}

export function subscribeTenantChanges(listener: (remote: boolean) => void): () => void {
  if (!tenantListeners.size) window.addEventListener("storage", onTenantStorage);
  tenantListeners.add(listener);
  return () => {
    tenantListeners.delete(listener);
    if (!tenantListeners.size) window.removeEventListener("storage", onTenantStorage);
  };
}

const listeners = new Set<(change: SessionChange) => void>();
let expired = false;

// This is a storage notification identifier, not a session credential.
// getRandomValues is available on HTTP origins where randomUUID is not.
function notificationNonce(): string {
  return Array.from(crypto.getRandomValues(new Uint32Array(4)), (value) => value.toString(16).padStart(8, "0")).join("");
}

function receive(change: SessionChange) {
  if (change === "expired" && expired) return;
  expired = change === "expired";
  // A listener installed while restoring a session already sees the new state.
  for (const listener of [...listeners]) {
    if (listeners.has(listener)) listener(change);
  }
}

function publish(change: SessionChange) {
  if (change === "expired" && expired) return;
  try {
    window.localStorage.setItem(storageKey, JSON.stringify({ type: change, nonce: notificationNonce() }));
  } catch {
    // Cookie authentication remains available when browser storage is disabled.
  }
  receive(change);
}

function onStorage(event: StorageEvent) {
  if (event.key !== storageKey || !event.newValue) return;
  try {
    const value = JSON.parse(event.newValue);
    if (value.type === "expired" || value.type === "authenticated") receive(value.type);
  } catch {
    // Ignore unrelated or malformed browser storage events.
  }
}

export function subscribeSessionChanges(listener: (change: SessionChange) => void): () => void {
  if (listeners.size === 0 && typeof window !== "undefined") window.addEventListener("storage", onStorage);
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0 && typeof window !== "undefined") window.removeEventListener("storage", onStorage);
  };
}

export function lastSessionChange(): string | null {
  try { return window.localStorage.getItem(storageKey); } catch { return null; }
}

/** Publish a new tenant generation before the shell reloads after a switch. */
export function notifyTenantChanged(tenantID: number) {
  try {
    window.localStorage.setItem(tenantStorageKey, JSON.stringify({ tenantID, nonce: notificationNonce() }));
  } catch {
    // Cookie authentication remains available when browser storage is disabled.
  }
  for (const listener of [...tenantListeners]) listener(false);
}

export function lastTenantChange(): string | null {
  try { return window.localStorage.getItem(tenantStorageKey); } catch { return null; }
}

export function notifySessionExpired() { publish("expired"); }
export function notifySessionAuthenticated() { publish("authenticated"); }
export function isSessionExpired() { return expired; }

export function startSessionActivity(): () => void {
  let lastAttempt = -Infinity;
  let pending = false;
  const controller = new AbortController();
  const onActivity = () => {
    if (expired || document.visibilityState !== "visible" || pending || Date.now() - lastAttempt < 60_000) return;
    lastAttempt = Date.now();
    pending = true;
    void fetch("/api/v1/auth/activity", { method: "POST", credentials: "include", signal: controller.signal })
      .then(async (response) => {
        if (response.status !== 401) return;
        const payload = await response.json();
        if (payload?.code === "AUTHENTICATION_REQUIRED") notifySessionExpired();
      })
      .catch(() => { /* Network errors do not establish that the session expired. */ })
      .finally(() => { pending = false; });
  };
  const events = ["pointerdown", "keydown", "input", "wheel", "touchmove"] as const;
  for (const event of events) document.addEventListener(event, onActivity, { capture: true, passive: true });
  return () => {
    controller.abort();
    for (const event of events) document.removeEventListener(event, onActivity, true);
  };
}
