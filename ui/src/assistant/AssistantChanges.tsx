import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger } from "@/components/ui/select";
import { api, type AIChangeCard } from "../api";
import { useAssistant } from "./AssistantContext";

export function PermissionMode() {
  const { t } = useTranslation("ai");
  const { permissionMode, setPermissionMode, permissionModes } = useAssistant();
  if (!permissionModes.length) return null;
  return <div className="mb-2 flex items-center gap-2">
    <span className="text-xs text-fg-muted" id="assistant-permission-label">{t("changes.permission")}</span>
    <Select value={permissionMode} onValueChange={setPermissionMode} size="sm">
      <SelectTrigger aria-labelledby="assistant-permission-label" />
      <SelectContent>{permissionModes.map((mode) => <SelectItem key={mode} value={mode}>{t(`changes.modes.${mode}`)}</SelectItem>)}</SelectContent>
    </Select>
  </div>;
}

// The server owns authorization, classification and exact saved requests.
// A lost response ends this card locally; there is no retry of an unknown write.
export function ChangeCard({ card, onResult }: { card: AIChangeCard; onResult: (card: AIChangeCard) => void }) {
  const { t } = useTranslation("ai");
  const [current, setCurrent] = useState(card);
  const [busy, setBusy] = useState(false);
  const [expired, setExpired] = useState(card.status === "pending" && Date.parse(card.expires_at) <= Date.now());
  const active = useRef<AbortController | null>(null);
  const submitted = useRef(false);
  useEffect(() => {
    if (current.status !== "pending") return;
    const remaining = Date.parse(current.expires_at) - Date.now();
    if (remaining <= 0) { setExpired(true); return; }
    const timer = window.setTimeout(() => setExpired(true), remaining);
    return () => window.clearTimeout(timer);
  }, [current]);
  useEffect(() => () => active.current?.abort(), []);
  const decide = async (decision: "confirm" | "ignore") => {
    if (submitted.current || expired || current.status !== "pending" || !current.id) return;
    submitted.current = true;
    setBusy(true);
    onResult({ ...current, status: "running" });
    const ac = new AbortController(); active.current = ac;
    let result: AIChangeCard;
    try { result = await api.aiChangeDecision(current.id, decision, ac.signal); }
    catch { result = { ...current, status: "unknown" }; }
    active.current = null;
    setBusy(false); setCurrent(result); onResult(result);
  };
  const status = busy ? "running" : expired && current.status === "pending" ? "expired" : current.status;
  const disabled = busy || expired || current.status !== "pending";
  return <section className="rounded-lg border border-border bg-surface-raised p-3" aria-label={t("changes.title")}>
    <p className="m-0 mb-2 text-sm font-semibold" role="status">{t(`changes.status.${status}`)}</p>
    <ol className="m-0 flex list-decimal flex-col gap-3 pl-5">
      {current.actions.map((action, i) => <li key={i}>
        <div className="flex flex-wrap items-center gap-2 text-xs"><strong>{action.method}</strong><code>{action.path}</code><span>{t(`changes.impact.${action.impact}`)}</span></div>
        <p className="my-1 text-sm">{action.reason}</p>
        <pre className="max-h-48 overflow-auto whitespace-pre-wrap rounded-md bg-surface p-2 text-xs">{action.body_json || "null"}</pre>
        {current.results?.[i] && <p className="my-1 text-xs">{t(`changes.status.${current.results[i].status}`)} {current.results[i].http_status ?? ""}</p>}
      </li>)}
    </ol>
    {(card.status === "pending" || busy) && <div className="mt-3 flex gap-2">
      <Button size="sm" disabled={disabled} onClick={() => void decide("confirm")}>{t("changes.confirm")}</Button>
      <Button variant="secondary" size="sm" disabled={disabled} onClick={() => void decide("ignore")}>{t("changes.ignore")}</Button>
      {busy && <Button variant="ghost" size="sm" onClick={() => active.current?.abort()}>{t("changes.cancel")}</Button>}
    </div>}
  </section>;
}
