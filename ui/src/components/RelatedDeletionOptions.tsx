import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api } from "../api";
import type { RelatedDeletionPreview } from "../relatedDeletion";
import { Button } from "./ui/button";
import { Checkbox } from "./ui/checkbox";

type PreviewState = { key: string; preview?: RelatedDeletionPreview; error?: string; checked: boolean };

export function useRelatedDeletion(kind: "model" | "node", target: number | string | null) {
  const [attempt, setAttempt] = useState(0);
  const key = target == null ? "" : `${kind}:${target}:${attempt}`;
  const [state, setState] = useState<PreviewState>({ key: "", checked: false });
  useEffect(() => {
    if (target == null) { setState({ key: "", checked: false }); return; }
    let current = true;
    setState({ key, checked: false });
    const load = kind === "model" ? api.modelDeletionPreview(Number(target)) : api.nodeDeletionPreview(String(target));
    load.then(preview => { if (current) setState({ key, preview, checked: false }); })
      .catch((error: Error) => { if (current) setState({ key, error: error.message, checked: false }); });
    return () => { current = false; };
  }, [kind, target, key, attempt]);
  const active = state.key === key && key !== "" ? state : undefined;
  const preview = active?.preview;
  return {
    preview,
    loading: target != null && !preview && !active?.error,
    error: active?.error,
    checked: active?.checked ?? false,
    selectedIDs: preview && active?.checked ? preview.eligible_ids : [],
    canDelete: !!preview && (active?.checked ? preview.can_delete_with_related : preview.can_delete),
    selectRelated: (checked: boolean) => setState(current => current.key === key ? { ...current, checked } : current),
    reload: () => setAttempt(value => value + 1),
  };
}

export function RelatedDeletionOptions({ state, disabled = false }: { state: ReturnType<typeof useRelatedDeletion>; disabled?: boolean }) {
  const { t } = useTranslation("models");
  const { t: tc } = useTranslation("common");
  if (state.loading) return <p role="status">{t("relatedDeletion.loading")}</p>;
  if (state.error) return <div role="alert"><p>{state.error}</p><Button size="sm" variant="secondary" disabled={disabled} onClick={state.reload}>{t("relatedDeletion.retry")}</Button></div>;
  const plan = state.preview;
  if (!plan?.related_deployments.length) return null;
  return <section aria-label={t("relatedDeletion.title")} className="space-y-3">
    <p>{t("relatedDeletion.description")}</p>
    <ul className="space-y-1">
      {plan.related_deployments.map(row => <li key={row.id}>
        <strong>{row.name || `#${row.id}`}</strong>
        {row.reason_code && <span className="ml-2 text-fg-secondary">{tc(`apiError.${row.reason_code}`)}</span>}
      </li>)}
    </ul>
    <label className="flex items-center gap-2">
      <Checkbox checked={state.checked} disabled={disabled || !plan.can_delete_with_related} onCheckedChange={checked => state.selectRelated(checked)} />
      <span>{t("relatedDeletion.include", { count: plan.eligible_ids.length })}</span>
    </label>
    {plan.eligible_ids.length > plan.limit && <p role="alert">{t("relatedDeletion.limit", { count: plan.limit })}</p>}
  </section>;
}
