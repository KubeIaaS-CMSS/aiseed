import { useCallback, useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import PageHeader from "../components/PageHeader";
import { api, type AuditEvent, type PlatformTenant, type TenantGrant, type TenantManagement, type TenantMember, type TenantQuota } from "../api";
import { apiErrorText } from "../apiError";
import PlatformLocalAccountsPanel from "./PlatformLocalAccountsPanel";
import TenantInvitationsPanel from "./TenantInvitationsPanel";
import GrantRevocationDialog from "./GrantRevocationDialog";

function Section({ title, children }: { title: string; children: ReactNode }) {
  return <section className="rounded-xl border border-border-subtle bg-surface-raised p-4"><h2 className="mb-3 text-heading-sm">{title}</h2>{children}</section>;
}
function Table({ title, children, empty, emptyText }: { title: string; children: ReactNode; empty: boolean; emptyText: string }) {
  return empty ? <p>{emptyText}</p> : <div className="overflow-x-auto"><table aria-label={title} className="w-full border-collapse text-body"><tbody>{children}</tbody></table></div>;
}

export default function TenantManagementPage() {
  const { t } = useTranslation("tenant");
  const { t: tc } = useTranslation("common");
  const [descriptor, setDescriptor] = useState<TenantManagement>();
  const [members, setMembers] = useState<TenantMember[]>([]);
  const [quotas, setQuotas] = useState<TenantQuota[]>([]);
  const [grants, setGrants] = useState<TenantGrant[]>([]);
  const [revoking, setRevoking] = useState<TenantGrant>();
  const [platformTenants, setPlatformTenants] = useState<PlatformTenant[]>([]);
  const [accountTenant, setAccountTenant] = useState<PlatformTenant>();
  const [audit, setAudit] = useState<AuditEvent[]>([]);
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [reason, setReason] = useState("");
  const generation = useRef(0);

  const load = useCallback(async () => {
    const current = ++generation.current;
    setBusy(true); setError("");
    setDescriptor(undefined); setMembers([]); setQuotas([]); setGrants([]); setAudit([]); setPlatformTenants([]); setAccountTenant(undefined); setRevoking(undefined);
    try {
      const scope = await api.tenantManagement();
      if (current !== generation.current) return;
      const [memberRows, quotaRows, grantRows, auditRows] = await Promise.all([
        scope.members ? api.tenantMembers() : undefined, scope.quotas ? api.tenantQuotas() : undefined,
        scope.grants ? api.tenantGrants() : undefined, scope.audit ? api.tenantAudit() : undefined,
      ]);
      if (current !== generation.current) return;
      setDescriptor(scope); setMembers(memberRows?.items ?? []); setQuotas(quotaRows?.items ?? []);
      setGrants(grantRows?.items ?? []); setAudit(auditRows?.items ?? []);
    } catch (err) { if (current === generation.current) setError(apiErrorText(tc, err)); }
    finally { if (current === generation.current) setBusy(false); }
  }, [tc]);
  useEffect(() => { void load(); return () => { generation.current++; }; }, [load]);

  const mutate = async (action: () => Promise<unknown>) => {
    const current = generation.current;
    setBusy(true); setError(""); setNotice("");
    try {
      await action();
      if (current !== generation.current) return false;
      await load(); setNotice(t("management.saved")); return true;
    } catch (err) { if (current === generation.current) setError(apiErrorText(tc, err)); return false; }
    finally { if (current === generation.current) setBusy(false); }
  };
  const createLocalAccount = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const form = event.currentTarget, data = new FormData(form);
    if (await mutate(() => api.createTenantLocalAccount(String(data.get("username")), String(data.get("password")), String(data.get("role"))))) form.reset();
  };
  const saveGrant = async (event: FormEvent<HTMLFormElement>, row: TenantGrant) => {
    event.preventDefault();
    const actions = new FormData(event.currentTarget).getAll("actions").map(String);
    await mutate(() => api.putTenantGrant(row.resource_type, row.resource_id, actions));
  };
  const loadPlatform = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault(); setBusy(true); setError("");
    const current = generation.current;
    try { const rows = await api.platformTenants(reason); if (current === generation.current) setPlatformTenants(rows.items); }
    catch (err) { if (current === generation.current) setError(apiErrorText(tc, err)); }
    finally { if (current === generation.current) setBusy(false); }
  };
  const empty = t("management.empty");
  return <div>
    <PageHeader title={t("management.title")} description={t("management.description")} extra={<button disabled={busy} onClick={() => void load()}>{t("management.refresh")}</button>} />
    {busy && <p role="status">{t("management.loading")}</p>}
    {error && <p role="alert">{error}</p>}
    {notice && <p role="status">{notice}</p>}
    <fieldset disabled={busy} className="space-y-4">
      {descriptor?.members && <Section title={t("management.members")}>
        <Table title={t("management.members")} empty={!members.length} emptyText={empty}>
          <tr><th>{t("management.username")}</th><th>{t("management.accountID")}</th><th>{t("management.role")}</th><th>{t("management.status")}</th></tr>
          {members.map(row => <tr key={row.user_id}><td>{row.username}</td><td>{row.user_id}</td><td><select aria-label={t("management.role") + " " + row.username} value={row.role} onChange={event => { const role = event.target.value; void mutate(() => api.updateTenantMember(row.user_id, role, row.status)); }}>{descriptor.roles.map(role => <option key={role} value={role}>{t("roles." + role)}</option>)}</select></td><td><select aria-label={t("management.status") + " " + row.username} value={row.status} onChange={event => { const status = event.target.value; void mutate(() => api.updateTenantMember(row.user_id, row.role, status)); }}>{descriptor.member_statuses.map(status => <option key={status} value={status}>{t("statuses." + status)}</option>)}</select></td></tr>)}
        </Table>
        {descriptor.create_local_accounts && <form aria-label={t("management.createLocalAccount")} onSubmit={event => void createLocalAccount(event)} className="mt-4 flex flex-wrap gap-2">
          <label>{t("management.username")}<input name="username" autoComplete="off" required /></label>
          <label>{t("management.initialPassword")}<input name="password" type="password" autoComplete="new-password" required /></label>
          <label>{t("management.role")}<select name="role">{descriptor.roles.map(role => <option key={role} value={role}>{t("roles." + role)}</option>)}</select></label>
          <button type="submit">{t("management.createLocalAccount")}</button>
        </form>}
      </Section>}
      {descriptor?.accept_invitations && <TenantInvitationsPanel key={descriptor.tenant_id} manage={descriptor.manage_invitations} roles={descriptor.roles} />}
      {descriptor?.quotas && <Section title={t("management.quotas")}>
        <p>{t("management.quotaZero")}</p>
        <Table title={t("management.quotas")} empty={!quotas.length} emptyText={empty}>
          <tr><th>{t("management.dimension")}</th><th>{t("management.limit")}</th><th>{t("management.reserved")}</th><th>{t("management.running")}</th></tr>
          {quotas.map(row => <tr key={row.dimension}><td>{row.dimension}</td><td><form onSubmit={event => { event.preventDefault(); const value = Number(new FormData(event.currentTarget).get("limit")); void mutate(() => api.setTenantQuota(row.dimension, value)); }}><label>{t("management.limit") + " " + row.dimension}<input name="limit" type="number" step="1" required defaultValue={row.limit} /></label><button type="submit">{t("management.saveQuota")}</button></form></td><td>{row.reserved}</td><td>{row.running}</td></tr>)}
        </Table>
      </Section>}
      {descriptor?.grants && <Section title={t("management.grants")}>
        <p>{t("management.grantScope")}</p>
        <Table title={t("management.grants")} empty={!grants.length} emptyText={empty}>
          <tr><th>{t("management.resource")}</th><th>{t("management.actions")}</th><th>{t("management.status")}</th></tr>
          {grants.map(row => <tr key={row.id}><td>{row.resource_type} · {row.resource_id}</td><td><form aria-label={t("management.actions") + " " + row.resource_type + " " + row.resource_id} onSubmit={event => void saveGrant(event, row)}>
            {row.allowed_actions.map(action => <label key={action}><input type="checkbox" name="actions" value={action} defaultChecked={row.actions[action as keyof typeof row.actions]} />{t("actions." + action)}</label>)}
            <button type="submit" disabled={!row.allowed_actions.length}>{t("management.saveGrant")}</button>
            <button type="button" onClick={() => setRevoking(row)}>{t("management.revokeGrant")}</button>
          </form></td><td>{t("statuses." + row.status)}</td></tr>)}
        </Table>
      </Section>}
      {descriptor?.platform && <Section title={t("management.platformTenants")}>
        <form onSubmit={event => void loadPlatform(event)}><label>{t("management.accessReason")}<input required value={reason} onChange={event => { setReason(event.target.value); setPlatformTenants([]); setAccountTenant(undefined); }} /></label><button type="submit">{t("management.loadPlatform")}</button></form>
        <Table title={t("management.platformTenants")} empty={!platformTenants.length} emptyText={empty}>
          {platformTenants.map(row => <tr key={row.id}><td>{row.name}</td><td>{row.slug}</td><td><form onSubmit={event => { event.preventDefault(); const status = String(new FormData(event.currentTarget).get("status")); void mutate(() => api.updatePlatformTenant(row.id, status, reason)); }}><label>{t("management.status") + " " + row.name}<select name="status" defaultValue={row.status}>{descriptor.platform_statuses.map(status => <option key={status} value={status}>{t("statuses." + status)}</option>)}</select></label><button type="submit">{t("management.saveStatus")}</button></form></td><td><button type="button" aria-pressed={accountTenant?.id === row.id} onClick={() => setAccountTenant(row)}>{t("management.platformLocalAccounts", { tenant: row.name })}</button></td></tr>)}
        </Table>
        {accountTenant && <PlatformLocalAccountsPanel key={accountTenant.id} tenantID={accountTenant.id} tenantName={accountTenant.name} reason={reason} />}
      </Section>}
      {descriptor?.audit && <Section title={t("management.audit")}>
        <Table title={t("management.audit")} empty={!audit.length} emptyText={empty}>{audit.map(row => <tr key={row.id}><td>{row.action}</td><td>{row.resource_type ? row.resource_type + " · " + (row.resource_id ?? "") : "—"}</td><td>{row.result_code}</td><td>{row.created_at}</td></tr>)}</Table>
      </Section>}
    </fieldset>
    {descriptor?.grants && revoking && <GrantRevocationDialog key={revoking.id} grant={revoking}
      onClose={() => setRevoking(undefined)} onRevoked={() => { setNotice(t("management.saved")); void load(); }} />}
  </div>;
}
