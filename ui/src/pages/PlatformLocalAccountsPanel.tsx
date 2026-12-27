import { useEffect, useRef, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { api } from "../api";
import type { PlatformLocalAccount, PlatformLocalAccountsPage } from "../api/tenant";
import { apiErrorText } from "../apiError";

export default function PlatformLocalAccountsPanel({ tenantID, tenantName, reason }: { tenantID: number; tenantName: string; reason: string }) {
  const { t } = useTranslation("tenant");
  const { t: tc } = useTranslation("common");
  const [page, setPage] = useState<PlatformLocalAccountsPage>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const generation = useRef(0);
  useEffect(() => () => { generation.current++; }, []);

  const load = async (after?: number, change?: { row: PlatformLocalAccount; status: string }) => {
    const current = ++generation.current;
    setBusy(true); setError(""); setNotice("");
    let updated = false;
    try {
      if (change) {
        await api.updatePlatformLocalAccount(tenantID, change.row.user_id, change.status, reason);
        updated = true;
        if (current !== generation.current) return;
      }
      const result = await api.platformLocalAccounts(tenantID, reason, after);
      if (current !== generation.current) return;
      setPage(existing => after === undefined || !existing ? result : { ...result, items: [...existing.items, ...result.items] });
      if (updated) setNotice(t("management.saved"));
    } catch (err) {
      if (current === generation.current) {
        setError(apiErrorText(tc, err));
        if (updated) {
          setPage(undefined);
          setNotice(t("management.saved"));
        }
      }
    } finally { if (current === generation.current) setBusy(false); }
  };

  const save = (event: FormEvent<HTMLFormElement>, row: PlatformLocalAccount) => {
    event.preventDefault();
    const status = new FormData(event.currentTarget).get("status");
    if (typeof status === "string" && status !== row.status) void load(undefined, { row, status });
  };

  const title = t("management.platformLocalAccounts", { tenant: tenantName });
  return <section aria-label={title} className="mt-4 space-y-3">
    <h3>{title}</h3>
    <p>{t("management.platformLocalAccountEffect")}</p>
    {busy && <p role="status">{t("management.loading")}</p>}
    {error && <p role="alert">{error}</p>}
    {notice && <p role="status">{notice}</p>}
    <button type="button" disabled={busy} onClick={() => void load()}>{page ? t("management.refresh") : t("management.loadLocalAccounts")}</button>
    {page && (page.items.length === 0 ? <p>{t("management.empty")}</p> : <table aria-label={title}>
      <thead><tr><th scope="col">{t("management.username")}</th><th scope="col">{t("management.accountStatus")}</th></tr></thead>
      <tbody>{page.items.map(row => <tr key={row.user_id}><td>{row.username}</td><td>
        <form key={row.status} onSubmit={event => save(event, row)}>
          <label>{t("management.accountStatusFor", { username: row.username })}<select disabled={busy} name="status" defaultValue={row.status}>
            {page.statuses.map(status => <option key={status} value={status}>{t("statuses." + status)}</option>)}
          </select></label>
          <button type="submit" disabled={busy}>{t("management.saveStatus")}</button>
        </form>
      </td></tr>)}</tbody>
    </table>)}
    {page?.next_after !== undefined && <button type="button" disabled={busy} onClick={() => void load(page.next_after)}>{t("management.loadMoreAccounts")}</button>}
  </section>;
}
