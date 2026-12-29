import { useEffect, useRef, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { api } from "../api";
import type { PlatformLocalAccount, PlatformLocalAccountsPage } from "../api/tenant";
import { apiErrorText } from "../apiError";
import { Button } from "../components/ui/button";
import { Notice } from "../ui-kit/Notice";
import { EmptyLine, selectClass, tableClass, tdClass, thClass, rowClass } from "./tenantShared";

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
  return <section aria-label={title} className="rounded-xl border border-border-subtle bg-surface-floating">
    <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border-subtle px-5 py-3.5">
      <div className="min-w-0">
        <h3 className="text-body font-semibold text-fg-default">{title}</h3>
        <p className="mt-0.5 text-label text-fg-subtle">{t("management.platformLocalAccountEffect")}</p>
      </div>
      <Button type="button" variant="secondary" size="sm" disabled={busy} onClick={() => void load()}>
        {page ? t("management.refresh") : t("management.loadLocalAccounts")}
      </Button>
    </div>
    <div className="space-y-3 px-5 py-4">
      {busy && <p role="status" className="text-body text-fg-subtle">{t("management.loading")}</p>}
      {error && <Notice tone="danger" title={error} />}
      {notice && <Notice tone="info" title={notice} />}
      {page && (page.items.length === 0 ? <EmptyLine>{t("management.empty")}</EmptyLine> : <div className="overflow-x-auto">
        <table aria-label={title} className={tableClass}>
          <thead><tr>
            <th scope="col" className={thClass}>{t("management.username")}</th>
            <th scope="col" className={`${thClass} text-right`}>{t("management.accountStatus")}</th>
          </tr></thead>
          <tbody>{page.items.map(row => <tr key={row.user_id} className={rowClass}>
            <td className={`${tdClass} font-medium text-fg-default`}>{row.username}</td>
            <td className={tdClass}>
              <form key={row.status} onSubmit={event => save(event, row)} className="flex items-center justify-end gap-2">
                <select aria-label={t("management.accountStatusFor", { username: row.username })} disabled={busy} name="status" defaultValue={row.status} className={`${selectClass} w-32`}>
                  {page.statuses.map(status => <option key={status} value={status}>{t("statuses." + status)}</option>)}
                </select>
                <Button type="submit" variant="secondary" size="xs" disabled={busy}>{t("management.saveStatus")}</Button>
              </form>
            </td>
          </tr>)}</tbody>
        </table>
      </div>)}
      {page?.next_after !== undefined && <Button type="button" variant="secondary" size="sm" disabled={busy} onClick={() => void load(page.next_after)}>{t("management.loadMoreAccounts")}</Button>}
    </div>
  </section>;
}
