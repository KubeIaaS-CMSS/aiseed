import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { api, type TenantMembership } from "../api";
import { notifyTenantChanged, subscribeTenantChanges } from "../session";

interface TenantContextValue {
  memberships: TenantMembership[];
  activeTenantID: number;
  loading: boolean;
  switching: boolean;
  role: string;
  canWrite: boolean;
  refresh: () => Promise<void>;
  switchTenant: (tenantID: number) => Promise<void>;
}

const TenantContext = createContext<TenantContextValue | undefined>(undefined);

// A tenant viewer may read every tenant-scoped page but cannot mutate its
// resources. Unknown roles (before the membership list arrives, or outside a
// tenant provider) stay permissive: the server remains the authority and the
// UI only stops offering actions the active role cannot perform.
export function tenantRoleAllowsWrite(role: string | undefined): boolean {
  return role !== "tenant_viewer";
}

export function TenantProvider({ children }: { children: ReactNode }) {
  const [memberships, setMemberships] = useState<TenantMembership[]>([]);
  const [activeTenantID, setActiveTenantID] = useState(0);
  const [loading, setLoading] = useState(true);
  const [switching, setSwitching] = useState(false);
  const switchingRef = useRef(false);
  const activeTenantRef = useRef(0);
  activeTenantRef.current = activeTenantID;

  const refresh = useCallback(async () => {
    setLoading(true);
    try {
      const result = await api.tenants();
      setMemberships(result.memberships ?? []);
      setActiveTenantID(result.active_tenant_id ?? 0);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => { void refresh(); }, [refresh]);

  useEffect(() => subscribeTenantChanges((remote) => {
    if (remote) window.location.reload();
  }), []);

  const switchTenant = useCallback(async (tenantID: number) => {
    if (switchingRef.current || tenantID === activeTenantRef.current) return;
    switchingRef.current = true;
    setSwitching(true);
    try {
      await api.switchTenant(tenantID);
      notifyTenantChanged(tenantID);
      // The server replaces the session and every page query is tenant scoped.
      // Reloading clears stale query/SSE/WebSocket state in one place.
      window.location.reload();
    } catch (err) {
      switchingRef.current = false;
      setSwitching(false);
      throw err;
    }
  }, []);

  const role = memberships.find((item) => item.tenant_id === activeTenantID)?.role ?? "";
  const value = useMemo(
    () => ({ memberships, activeTenantID, loading, switching, role, canWrite: tenantRoleAllowsWrite(role), refresh, switchTenant }),
    [memberships, activeTenantID, loading, switching, role, refresh, switchTenant],
  );
  return <TenantContext.Provider value={value}>{children}</TenantContext.Provider>;
}

export function useTenantContext(): TenantContextValue {
  const context = useContext(TenantContext);
  if (!context) throw new Error("useTenantContext must be used within TenantProvider");
  return context;
}

/** The active tenant membership role, or undefined outside a tenant provider. */
export function useTenantRole(): string | undefined {
  return useContext(TenantContext)?.role;
}

/** Whether the active tenant role can mutate tenant resources. */
export function useTenantCanWrite(): boolean {
  const context = useContext(TenantContext);
  return context ? context.canWrite : true;
}
