import { useEffect, useRef, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { api, type TenantInvitation } from "../api";
import { apiErrorText } from "../apiError";
import CopyButton from "../components/CopyButton";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";
import { useSessionUser } from "../components/sessionUser";
import { useTenantContext } from "../components/tenantContext";
import { formatTimeSec } from "../i18n/datetime";
import { Notice } from "../ui-kit/Notice";
import { PasswordInput } from "../ui-kit/PasswordInput";
import { EmptyLine, Field, FormBar, selectClass } from "./tenantShared";

export default function TenantInvitationsPanel({ manage, roles }: { manage: boolean; roles: string[] }) {
  const { t } = useTranslation("tenant");
  const { t: tc } = useTranslation("common");
  const { refresh } = useTenantContext();
  const account = useSessionUser();
  const pending = useRef<AbortController | undefined>(undefined);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [code, setCode] = useState("");
  const [items, setItems] = useState<TenantInvitation[]>();
  const [next, setNext] = useState<number>();
  useEffect(() => () => pending.current?.abort(), []);

  const run = async (action: (signal: AbortSignal) => Promise<void>) => {
    if (pending.current) return;
    const request = new AbortController();
    pending.current = request;
    setBusy(true); setError(""); setNotice("");
    try { await action(request.signal); }
    catch (err) { if (!request.signal.aborted) setError(apiErrorText(tc, err)); }
    finally {
      pending.current = undefined;
      if (!request.signal.aborted) setBusy(false);
    }
  };
  const load = async (signal: AbortSignal, after?: number) => {
    const page = await api.tenantInvitations(after, signal);
    if (signal.aborted) return;
    setItems(rows => after === undefined ? page.items : [...(rows ?? []), ...page.items]);
    setNext(page.next_after);
  };
  const issue = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const form = event.currentTarget, data = new FormData(form);
    void run(async signal => {
      setCode("");
      const issued = await api.issueTenantInvitation(Number(data.get("account")), String(data.get("role")), signal);
      if (signal.aborted) return;
      form.reset();
      setCode(issued.code);
      await load(signal);
    });
  };
  const accept = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const form = event.currentTarget, data = new FormData(form);
    void run(async signal => {
      const membership = await api.acceptTenantInvitation(String(data.get("code")), signal);
      if (signal.aborted) return;
      form.reset();
      setNotice(t("management.invitationAccepted", { tenant: membership.name }));
      await refresh();
    });
  };

  return <section id="tenant-invitations" aria-label={t("management.invitations")} className="scroll-mt-6 overflow-hidden rounded-xl border border-border bg-surface-floating">
    <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border-subtle px-5 py-3.5">
      <div className="min-w-0">
        <h2 className="text-heading-sm font-semibold text-fg-default">{t("management.invitations")}</h2>
        <p className="mt-0.5 text-label text-fg-subtle">{t("management.invitationsDesc")}</p>
      </div>
      {account && <span className="rounded-lg border border-border-subtle bg-surface-raised px-2.5 py-1 font-mono text-label text-fg-muted">{t("management.yourAccountID", { id: account.id })}</span>}
    </div>

    <div className="space-y-4 px-5 py-4">
      {error && <Notice tone="danger" title={error} />}
      {notice && <Notice tone="info" title={notice} />}
      {busy && <p role="status" className="text-body text-fg-subtle">{t("management.loading")}</p>}
      <fieldset disabled={busy} className="space-y-3">
        <FormBar title={t("management.acceptInvitation")} description={t("management.acceptInvitationHelp")}>
          <form aria-label={t("management.acceptInvitation")} onSubmit={accept} className="flex flex-wrap items-end gap-3">
            <Field label={t("management.invitationCode")} htmlFor="tenant-invite-code" className="min-w-[220px] flex-1">
              <PasswordInput id="tenant-invite-code" name="code" autoComplete="off" required />
            </Field>
            <Button type="submit" variant="primary">{t("management.acceptInvitation")}</Button>
          </form>
        </FormBar>

        {manage && <>
          <FormBar title={t("management.issueInvitation")} description={t("management.issueInvitationHelp")}>
            <form aria-label={t("management.issueInvitation")} onSubmit={issue} className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] sm:items-end">
              <Field label={t("management.recipientAccountID")} htmlFor="tenant-invite-account">
                <Input id="tenant-invite-account" name="account" type="number" step="1" min="1" required />
              </Field>
              <Field label={t("management.role")} htmlFor="tenant-invite-role">
                <select id="tenant-invite-role" name="role" className={selectClass}>{roles.map(role => <option key={role} value={role}>{t("roles." + role)}</option>)}</select>
              </Field>
              <Button type="submit" variant="primary">{t("management.issueInvitation")}</Button>
            </form>
          </FormBar>

          {code && <div className="rounded-lg border border-info-border/40 bg-info-surface px-4 py-3">
            <div className="flex flex-wrap items-end gap-3">
              <Field label={t("management.newInvitationCode")} htmlFor="tenant-new-invite-code" className="min-w-[220px] flex-1">
                <Input id="tenant-new-invite-code" readOnly value={code} className="font-mono" />
              </Field>
              <CopyButton text={code} label={t("management.copyInvitationCode")} />
              <Button type="button" variant="ghost" size="sm" onClick={() => setCode("")}>{t("management.hideInvitationCode")}</Button>
            </div>
            <p className="mt-2 text-label text-fg-subtle">{t("management.shareInvitation")}</p>
          </div>}

          <div className="pt-1">
            <Button type="button" variant="secondary" size="sm" disabled={busy} onClick={() => void run(signal => load(signal))}>{t("management.loadInvitations")}</Button>
          </div>
          {items?.length === 0 && <EmptyLine>{t("management.noInvitations")}</EmptyLine>}
          {items !== undefined && items.length > 0 && <ul className="divide-y divide-border-subtle rounded-lg border border-border-subtle">
            {items.map(row => <li key={row.id} className="flex flex-wrap items-center justify-between gap-3 px-4 py-2.5">
              <div className="min-w-0">
                <span className="text-body text-fg-default">{t("management.invitationSummary", { id: row.recipient_user_id, role: t("roles." + row.role) })}</span>
                <time dateTime={row.expires_at} className="ml-3 font-mono text-label text-fg-subtle">{formatTimeSec(row.expires_at)}</time>
              </div>
              <Button type="button" variant="ghost" size="xs" className="text-fg-danger hover:text-fg-danger" onClick={() => void run(async signal => {
                await api.revokeTenantInvitation(row.id, signal);
                if (!signal.aborted) {
                  setCode("");
                  await load(signal);
                }
              })}>{t("management.revokeInvitation", { id: row.id })}</Button>
            </li>)}
          </ul>}
          {next !== undefined && <Button type="button" variant="secondary" size="sm" disabled={busy} onClick={() => void run(signal => load(signal, next))}>{t("management.loadMoreInvitations")}</Button>}
        </>}
      </fieldset>
    </div>
  </section>;
}
