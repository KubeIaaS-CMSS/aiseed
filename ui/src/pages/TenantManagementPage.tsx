import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import PageHeader from "../components/PageHeader";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";
import { api, type AuditEvent, type PlatformTenant, type TenantGrant, type TenantManagement, type TenantMember, type TenantQuota } from "../api";
import { apiErrorText } from "../apiError";
import { formatTimeSec } from "../i18n/datetime";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { Notice } from "../ui-kit/Notice";
import { PasswordInput } from "../ui-kit/PasswordInput";
import GrantRevocationDialog from "./GrantRevocationDialog";
import PlatformLocalAccountsPanel from "./PlatformLocalAccountsPanel";
import TenantInvitationsPanel from "./TenantInvitationsPanel";
import { EmptyLine, Field, FormBar, Panel, rowClass, selectClass, statusDotClass, StatusBadge, tableClass, tdClass, thClass } from "./tenantShared";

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
  const sections: { id: string; label: string }[] = [];
  if (descriptor?.members) sections.push({ id: "tenant-members", label: t("management.members") });
  if (descriptor?.accept_invitations) sections.push({ id: "tenant-invitations", label: t("management.invitations") });
  if (descriptor?.quotas) sections.push({ id: "tenant-quotas", label: t("management.quotas") });
  if (descriptor?.grants) sections.push({ id: "tenant-grants", label: t("management.grants") });
  if (descriptor?.platform) sections.push({ id: "tenant-platform", label: t("management.platformTenants") });
  if (descriptor?.audit) sections.push({ id: "tenant-audit", label: t("management.audit") });

  return <div className="space-y-5">
    <PageHeader
      title={t("management.title")}
      description={t("management.description")}
      extra={<Button variant="secondary" size="sm" leadingIcon={ConsoleIcon.refresh} disabled={busy} onClick={() => void load()}>{t("management.refresh")}</Button>}
    />

    {busy && <p role="status" className="text-body text-fg-subtle">{t("management.loading")}</p>}
    {error && <Notice tone="danger" title={error} />}
    {notice && <Notice tone="info" title={notice} />}

    {sections.length > 1 && <nav aria-label={t("management.sections")} className="flex flex-wrap gap-1.5">
      {sections.map(section => <a key={section.id} href={`#${section.id}`}
        className="rounded-lg border border-border bg-surface-floating px-3 py-1.5 text-label font-medium text-fg-muted transition-colors hover:border-input-hover hover:text-fg-default">
        {section.label}
      </a>)}
    </nav>}

    <fieldset disabled={busy} className="space-y-5">
      {descriptor?.members && <Panel id="tenant-members" title={t("management.members")} description={t("management.membersDesc")} count={members.length}>
        {members.length === 0 ? <EmptyLine>{empty}</EmptyLine> : <div className="overflow-x-auto">
          <table aria-label={t("management.members")} className={tableClass}>
            <thead><tr>
              <th scope="col" className={thClass}>{t("management.username")}</th>
              <th scope="col" className={thClass}>{t("management.accountID")}</th>
              <th scope="col" className={`${thClass} w-44`}>{t("management.role")}</th>
              <th scope="col" className={`${thClass} w-48`}>{t("management.status")}</th>
            </tr></thead>
            <tbody>{members.map(row => <tr key={row.user_id} className={rowClass}>
              <td className={`${tdClass} font-medium text-fg-default`}>{row.username}</td>
              <td className={`${tdClass} tabular-nums text-fg-muted`}>{row.user_id}</td>
              <td className={tdClass}>
                <select aria-label={t("management.role") + " " + row.username} value={row.role} onChange={event => { const role = event.target.value; void mutate(() => api.updateTenantMember(row.user_id, role, row.status)); }} className={selectClass}>
                  {descriptor.roles.map(role => <option key={role} value={role}>{t("roles." + role)}</option>)}
                </select>
              </td>
              <td className={tdClass}>
                <div className="relative flex items-center">
                  <span aria-hidden="true" className={`pointer-events-none absolute left-2.5 size-2 rounded-full ${statusDotClass(row.status)}`} />
                  <select aria-label={t("management.status") + " " + row.username} value={row.status} onChange={event => { const status = event.target.value; void mutate(() => api.updateTenantMember(row.user_id, row.role, status)); }} className={`${selectClass} pl-7`}>
                    {descriptor.member_statuses.map(status => <option key={status} value={status}>{t("statuses." + status)}</option>)}
                  </select>
                </div>
              </td>
            </tr>)}</tbody>
          </table>
        </div>}
        {descriptor.create_local_accounts && <FormBar title={t("management.createLocalAccount")} description={t("management.passwordPolicy")}>
          <form aria-label={t("management.createLocalAccount")} onSubmit={event => void createLocalAccount(event)}
            className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_auto] sm:items-end">
            <Field label={t("management.username")} htmlFor="tenant-local-username">
              <Input id="tenant-local-username" name="username" autoComplete="off" required />
            </Field>
            <Field label={t("management.initialPassword")} htmlFor="tenant-local-password">
              <PasswordInput id="tenant-local-password" name="password" autoComplete="new-password" minLength={8} required />
            </Field>
            <Field label={t("management.role")} htmlFor="tenant-local-role">
              <select id="tenant-local-role" name="role" className={selectClass}>{descriptor.roles.map(role => <option key={role} value={role}>{t("roles." + role)}</option>)}</select>
            </Field>
            <Button type="submit" variant="primary">{t("management.createLocalAccount")}</Button>
          </form>
        </FormBar>}
      </Panel>}

      {descriptor?.accept_invitations && <TenantInvitationsPanel key={descriptor.tenant_id} manage={descriptor.manage_invitations} roles={descriptor.roles} />}

      {descriptor?.quotas && <Panel id="tenant-quotas" title={t("management.quotas")} description={t("management.quotaZero")} count={quotas.length}>
        {quotas.length === 0 ? <EmptyLine>{empty}</EmptyLine> : <div className="overflow-x-auto">
          <table aria-label={t("management.quotas")} className={tableClass}>
            <thead><tr>
              <th scope="col" className={thClass}>{t("management.dimension")}</th>
              <th scope="col" className={thClass}>{t("management.limit")}</th>
              <th scope="col" className={`${thClass} text-right`}>{t("management.reserved")}</th>
              <th scope="col" className={`${thClass} text-right`}>{t("management.running")}</th>
            </tr></thead>
            <tbody>{quotas.map(row => <tr key={row.dimension} className={rowClass}>
              <td className={tdClass}>
                <div className="font-medium text-fg-default">{t("management.quotaDimensions." + row.dimension, { defaultValue: row.dimension })}</div>
                <div className="font-mono text-label text-fg-subtle">{row.dimension}</div>
              </td>
              <td className={tdClass}>
                <form onSubmit={event => { event.preventDefault(); const value = Number(new FormData(event.currentTarget).get("limit")); void mutate(() => api.setTenantQuota(row.dimension, value)); }}
                  className="flex items-center gap-2">
                  <Input name="limit" type="number" step="1" required defaultValue={row.limit}
                    aria-label={t("management.limit") + " " + row.dimension} className="h-8 w-28 tabular-nums" />
                  <Button type="submit" variant="secondary" size="xs">{t("management.saveQuota")}</Button>
                </form>
              </td>
              <td className={`${tdClass} text-right tabular-nums text-fg-muted`}>{row.reserved}</td>
              <td className={`${tdClass} text-right tabular-nums text-fg-muted`}>{row.running}</td>
            </tr>)}</tbody>
          </table>
        </div>}
      </Panel>}

      {descriptor?.grants && <Panel id="tenant-grants" title={t("management.grants")} description={t("management.grantScope")} count={grants.length}>
        {grants.length === 0 ? <EmptyLine>{empty}</EmptyLine> : <div className="space-y-3">
          {grants.map(row => <form key={row.id} aria-label={t("management.actions") + " " + row.resource_type + " " + row.resource_id}
            onSubmit={event => void saveGrant(event, row)}
            className="flex flex-wrap items-center gap-x-5 gap-y-2 rounded-lg border border-border-subtle px-4 py-3">
            <div className="min-w-0 flex-1">
              <div className="font-mono text-label text-fg-subtle">{row.resource_type} · {row.resource_id}</div>
              <div className="mt-2 flex flex-wrap gap-x-4 gap-y-2">
                {row.allowed_actions.map(action => <label key={action} className="inline-flex cursor-pointer items-center gap-2 text-body text-fg-default">
                  <input type="checkbox" name="actions" value={action} defaultChecked={row.actions[action as keyof typeof row.actions]} className="size-4 cursor-pointer accent-[var(--brand)]" />
                  <span>{t("actions." + action)}</span>
                </label>)}
              </div>
            </div>
            <div className="flex shrink-0 items-center gap-2">
              <StatusBadge status={row.status} label={t("statuses." + row.status)} />
              <Button type="submit" variant="secondary" size="xs" disabled={!row.allowed_actions.length}>{t("management.saveGrant")}</Button>
              <Button type="button" variant="ghost" size="xs" className="text-fg-danger hover:text-fg-danger" onClick={() => setRevoking(row)}>{t("management.revokeGrant")}</Button>
            </div>
          </form>)}
        </div>}
      </Panel>}

      {descriptor?.platform && <Panel id="tenant-platform" title={t("management.platformTenants")} description={t("platformAccessNotice")} count={platformTenants.length || undefined}>
        <FormBar title={t("management.accessReason")} description={t("management.accessReasonHelp")}>
          <form onSubmit={event => void loadPlatform(event)} className="flex flex-wrap items-end gap-3">
            <Field label={t("management.accessReason")} htmlFor="tenant-access-reason" className="min-w-[220px] flex-1">
              <Input id="tenant-access-reason" required value={reason} onChange={event => { setReason(event.target.value); setPlatformTenants([]); setAccountTenant(undefined); }} />
            </Field>
            <Button type="submit" variant="primary" loading={busy}>{t("management.loadPlatform")}</Button>
          </form>
        </FormBar>
        {platformTenants.length === 0 ? <EmptyLine>{empty}</EmptyLine> : <div className="overflow-x-auto">
          <table aria-label={t("management.platformTenants")} className={tableClass}>
            <thead><tr>
              <th scope="col" className={thClass}>{t("management.name")}</th>
              <th scope="col" className={thClass}>{t("management.slug")}</th>
              <th scope="col" className={thClass}>{t("management.status")}</th>
              <th scope="col" className={`${thClass} text-right`}>{t("management.actions")}</th>
            </tr></thead>
            <tbody>{platformTenants.map(row => <tr key={row.id} className={rowClass}>
              <td className={`${tdClass} font-medium text-fg-default`}>{row.name}</td>
              <td className={`${tdClass} font-mono text-label text-fg-muted`}>{row.slug}</td>
              <td className={tdClass}><StatusBadge status={row.status} label={t("statuses." + row.status)} /></td>
              <td className={tdClass}>
                <div className="flex flex-wrap items-center justify-end gap-2">
                  <form onSubmit={event => { event.preventDefault(); const status = String(new FormData(event.currentTarget).get("status")); void mutate(() => api.updatePlatformTenant(row.id, status, reason)); }}
                    className="flex items-center gap-2">
                    <select name="status" aria-label={t("management.status") + " " + row.name} defaultValue={row.status} className={`${selectClass} w-32`}>
                      {descriptor.platform_statuses.map(status => <option key={status} value={status}>{t("statuses." + status)}</option>)}
                    </select>
                    <Button type="submit" variant="secondary" size="xs">{t("management.saveStatus")}</Button>
                  </form>
                  <Button type="button" variant="ghost" size="xs" aria-pressed={accountTenant?.id === row.id}
                    onClick={() => setAccountTenant(row)}>{t("management.platformLocalAccounts", { tenant: row.name })}</Button>
                </div>
              </td>
            </tr>)}</tbody>
          </table>
        </div>}
        {accountTenant && <PlatformLocalAccountsPanel key={accountTenant.id} tenantID={accountTenant.id} tenantName={accountTenant.name} reason={reason} />}
      </Panel>}

      {descriptor?.audit && <Panel id="tenant-audit" title={t("management.audit")} description={t("management.auditDesc")} count={audit.length || undefined}>
        {audit.length === 0 ? <EmptyLine>{empty}</EmptyLine> : <div className="overflow-x-auto">
          <table aria-label={t("management.audit")} className={tableClass}>
            <thead><tr>
              <th scope="col" className={thClass}>{t("management.auditAction")}</th>
              <th scope="col" className={thClass}>{t("management.auditResource")}</th>
              <th scope="col" className={thClass}>{t("management.auditResult")}</th>
              <th scope="col" className={`${thClass} text-right`}>{t("management.auditTime")}</th>
            </tr></thead>
            <tbody>{audit.map(row => <tr key={row.id} className={rowClass}>
              <td className={`${tdClass} font-mono text-label text-fg-default`}>{row.action}</td>
              <td className={`${tdClass} text-fg-muted`}>{row.resource_type ? row.resource_type + " · " + (row.resource_id ?? "") : "—"}</td>
              <td className={tdClass}><StatusBadge status={row.result_code.toLowerCase()} label={row.result_code} /></td>
              <td className={`${tdClass} text-right tabular-nums text-fg-subtle`}>{formatTimeSec(row.created_at)}</td>
            </tr>)}</tbody>
          </table>
        </div>}
      </Panel>}
    </fieldset>
    {descriptor?.grants && revoking && <GrantRevocationDialog key={revoking.id} grant={revoking}
      onClose={() => setRevoking(undefined)} onRevoked={() => { setNotice(t("management.saved")); void load(); }} />}
  </div>;
}
