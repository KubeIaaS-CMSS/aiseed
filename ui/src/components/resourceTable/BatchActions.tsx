import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type BatchCapabilities, type BatchFilter, type BatchPreview, type BatchResult } from "../../api";
import { apiErrorText, APIError } from "../../apiError";
import { Button } from "../ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../ui/dialog";
import { Select, SelectContent, SelectItem, SelectTrigger } from "../ui/select";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";

// The selection is local to the open page. Paging keeps explicit IDs;
// changing a predicate clears both explicit and current-filter selections.
export function useBatchSelection(filter: BatchFilter) {
  const key = JSON.stringify(filter);
  const [state, setState] = useState({ key, ids: [] as number[], allMatching: false });
  let current = state;
  if (state.key !== key) {
    current = { key, ids: [], allMatching: false };
    setState(current);
  }
  return {
    ...current,
    setIDs: (ids: number[]) => setState(previous => {
      const retained = previous.key === key ? previous.ids.filter(id => ids.includes(id)) : [];
      return { key, ids: [...retained, ...ids.filter(id => !retained.includes(id))], allMatching: false };
    }),
    selectFilter: () => setState({ key, ids: [], allMatching: true }),
    clear: () => setState({ key, ids: [], allMatching: false }),
  };
}

type Selection = ReturnType<typeof useBatchSelection>;

export default function BatchActions({ resource, capabilities, filter, selection, onChanged }: {
  resource: "models" | "deployments";
  capabilities?: BatchCapabilities;
  filter: BatchFilter;
  selection: Selection;
  onChanged: () => void;
}) {
  const { t } = useTranslation("resourceBatch");
  const { t: tCommon } = useTranslation("common");
  const [action, setAction] = useState<string | null>(null);
  const [preview, setPreview] = useState<BatchPreview | null>(null);
  const [result, setResult] = useState<BatchResult | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [loading, setLoading] = useState(false);
  const [strategy, setStrategy] = useState("");
  const version = useRef(0);
  const mounted = useRef(true);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; version.current += 1; }; }, []);
  useEffect(() => { version.current += 1; setAction(null); setPreview(null); setResult(null); setError(""); setLoading(false); }, [selection.key]);
  const selected = selection.allMatching || selection.ids.length > 0;
  const actionText = (value: string) => t(`action.${resource === "models" ? "modelDelete" : value}`, { defaultValue: value });

  async function loadPreview(next: string) {
    const requestVersion = ++version.current;
    setAction(next); setPreview(null); setResult(null); setError(""); setLoading(true);
    const body = selection.allMatching ? { filter } : { ids: selection.ids };
    try {
      const value = resource === "models" ? await api.previewModelsBatch(next, body) : await api.previewDeploymentsBatch(next, body);
      if (mounted.current && requestVersion === version.current) {
        setPreview(value); setStrategy(value.default_restart_strategy ?? "");
      }
    } catch (e) {
      if (mounted.current && requestVersion === version.current) setError(apiErrorText(tCommon, e));
    } finally {
      if (mounted.current && requestVersion === version.current) setLoading(false);
    }
  }

  async function execute() {
    if (!preview || !action || busy) return;
    const requestVersion = ++version.current;
    setBusy(true); setError("");
    // Freeze the exact IDs the server showed in the confirmation. A growing
    // list cannot cause an unseen resource to be dispatched after confirmation.
    const body = { ids: preview.items.map(item => item.id), ...(action === "restart" ? { strategy } : {}) };
    try {
      const value = resource === "models" ? await api.executeModelsBatch(action, body) : await api.executeDeploymentsBatch(action, body);
      if (mounted.current && requestVersion === version.current) { setResult(value); selection.clear(); onChanged(); }
    } catch (e) {
      if (mounted.current && requestVersion === version.current) setError(apiErrorText(tCommon, e));
    } finally { if (mounted.current) setBusy(false); }
  }

  if (!capabilities?.actions.length) return null;
  const names = new Map(preview?.items.map(item => [item.id, item.name]));
  return <div className="flex flex-wrap items-center gap-2 px-4 py-3" role="group" aria-label={t("label")}>
    <Button variant="tertiary" size="sm" disabled={busy} onClick={selection.selectFilter}>{t("selectFilter")}</Button>
    {selected && <><span>{selection.allMatching ? t("filterSelected") : t("selected", { count: selection.ids.length })}</span>
      <Button variant="ghost" size="sm" disabled={busy} onClick={selection.clear}>{t("clear")}</Button></>}
    {capabilities.actions.map(value => <Button key={value} variant="secondary" size="sm" disabled={!selected || busy} onClick={() => void loadPreview(value)}>{actionText(value)}</Button>)}
    <Dialog open={action !== null} onOpenChange={(open, event) => { if (!open) { if (busy) event.cancel(); else { version.current += 1; setAction(null); } } }}>
      <DialogContent size="lg" closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={busy}>
        <DialogHeader><DialogTitle>{t("confirmTitle", { action: action ? actionText(action) : "" })}</DialogTitle></DialogHeader>
        <div className="flex min-h-0 max-h-[60dvh] flex-col gap-3 overflow-y-auto" aria-live="polite">
          {loading && <div role="status"><Spinner label={t("resolving")} />{t("resolving")}</div>}
          {error && <Notice tone="danger" title={error} />}
          {!loading && !preview && error && action && <Button variant="tertiary" onClick={() => void loadPreview(action)}>{tCommon("actions.retry")}</Button>}
          {preview && <>
            <p>{t("scope", { count: preview.items.length, maximum: preview.max_items })}</p>
            {resource === "models" && <p>{t("registrationOnly")}</p>}
            {!result && action === "restart" && <Select value={strategy} onValueChange={value => setStrategy(value ?? "")}>
              <SelectTrigger aria-label={t("strategy")} />
              <SelectContent>{(preview.restart_strategies ?? []).map(value => <SelectItem key={value} value={value}>{t(`strategyLabel.${value}`, { defaultValue: value })}</SelectItem>)}</SelectContent>
            </Select>}
            <ul className="flex flex-col gap-2">
              {(result?.items ?? preview.items).map(item => <li key={item.id}>
                <strong>{item.name || names.get(item.id) || `#${item.id}`}</strong>{" · "}
                <span>{t(`status.${item.status}`)}</span>
                {item.error && <p>{apiErrorText(tCommon, new APIError(item.error.code, item.error.params, item.error.message, 400))}</p>}
              </li>)}
            </ul>
          </>}
        </div>
        <DialogFooter>
          <Button variant="tertiary" disabled={busy} onClick={() => { version.current += 1; setAction(null); }}>{tCommon("actions.close")}</Button>
          {!result && <Button variant="primary" loading={busy} disabled={!preview || loading || busy} onClick={() => void execute()}>{t("confirm")}</Button>}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  </div>;
}
