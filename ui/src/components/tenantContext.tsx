import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { api, type TenantMembership } from "../api";
import { notifyTenantChanged, subscribeTenantChanges } from "../session";

interface TenantContextValue {
  memberships: TenantMembership[];
  activeTenantID: number;
  loading: boolean;
  refresh: () => Promise<void>;
  switchTenant: (tenantID: number) => Promise<void>;
}

const TenantContext = createContext<TenantContextValue | undefined>(undefined);

export function TenantProvider({ children }: { children: ReactNode }) {
  const [memberships, setMemberships] = useState<TenantMembership[]>([]);
  const [activeTenantID, setActiveTenantID] = useState(0);
  const [loading, setLoading] = useState(true);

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
    await api.switchTenant(tenantID);
    notifyTenantChanged(tenantID);
    // The server replaces the session and every page query is tenant scoped.
    // Reloading clears stale query/SSE/WebSocket state in one place.
    window.location.reload();
  }, []);

  const value = useMemo(() => ({ memberships, activeTenantID, loading, refresh, switchTenant }), [memberships, activeTenantID, loading, refresh, switchTenant]);
  return <TenantContext.Provider value={value}>{children}</TenantContext.Provider>;
}

export function useTenantContext(): TenantContextValue {
  const context = useContext(TenantContext);
  if (!context) throw new Error("useTenantContext must be used within TenantProvider");
  return context;
}
