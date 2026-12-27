import { useEffect, useRef, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { api, type TenantInvitation } from "../api";
import { apiErrorText } from "../apiError";
import { useSessionUser } from "../components/sessionUser";
import { useTenantContext } from "../components/tenantContext";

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

  return <section aria-label={t("management.invitations")} className="rounded-xl border border-border-subtle bg-surface-raised p-4">
    <h2 className="mb-3 text-heading-sm">{t("management.invitations")}</h2>
    {account && <p>{t("management.yourAccountID", { id: account.id })}</p>}
    {error && <p role="alert">{error}</p>}
    {notice && <p role="status">{notice}</p>}
    {busy && <p role="status">{t("management.loading")}</p>}
    <fieldset disabled={busy} className="space-y-3">
      <form aria-label={t("management.acceptInvitation")} onSubmit={accept} className="flex flex-wrap gap-2">
        <label>{t("management.invitationCode")}<input name="code" type="password" autoComplete="off" required /></label>
        <button type="submit">{t("management.acceptInvitation")}</button>
      </form>
      {manage && <>
        <form aria-label={t("management.issueInvitation")} onSubmit={issue} className="flex flex-wrap gap-2">
          <label>{t("management.recipientAccountID")}<input name="account" type="number" step="1" min="1" required /></label>
          <label>{t("management.role")}<select name="role">{roles.map(role => <option key={role} value={role}>{t("roles." + role)}</option>)}</select></label>
          <button type="submit">{t("management.issueInvitation")}</button>
        </form>
        {code && <div>
          <label>{t("management.newInvitationCode")}<input readOnly value={code} /></label>
          <p>{t("management.shareInvitation")}</p>
          <button type="button" onClick={() => setCode("")}>{t("management.hideInvitationCode")}</button>
        </div>}
        <button type="button" onClick={() => void run(signal => load(signal))}>{t("management.loadInvitations")}</button>
        {items?.length === 0 && <p>{t("management.noInvitations")}</p>}
        {items !== undefined && items.length > 0 && <ul>
          {items.map(row => <li key={row.id} className="flex flex-wrap gap-2">
            <span>{t("management.invitationSummary", { id: row.recipient_user_id, role: t("roles." + row.role) })}</span>
            <time dateTime={row.expires_at}>{new Date(row.expires_at).toLocaleString()}</time>
            <button type="button" onClick={() => void run(async signal => {
              await api.revokeTenantInvitation(row.id, signal);
              if (!signal.aborted) {
                setCode("");
                await load(signal);
              }
            })}>{t("management.revokeInvitation", { id: row.id })}</button>
          </li>)}
        </ul>}
        {next !== undefined && <button type="button" onClick={() => void run(signal => load(signal, next))}>{t("management.loadMoreInvitations")}</button>}
      </>}
    </fieldset>
  </section>;
}
