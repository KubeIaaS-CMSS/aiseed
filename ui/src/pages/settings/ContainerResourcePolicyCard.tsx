import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api } from "../../api";
import { apiErrorText } from "../../apiError";
import { useIsAdmin } from "../../components/useIsAdmin";
import { Card, CardHeader, CardTitle, CardDescription, CardContent, CardAction } from "../../components/ui/card";
import { Button } from "../../components/ui/button";
import { NumberInput } from "../../ui-kit/NumberInput";
import { Notice } from "../../ui-kit/Notice";

type Policy = { cpu_per_card_millis: number; memory_per_card_bytes: number };
export default function ContainerResourcePolicyCard() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const admin = useIsAdmin();
  const [draft, setDraft] = useState<Policy>();
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);
  const [saving, setSaving] = useState(false);
  const load = useCallback(async () => {
    try { const settings = await api.settings(); setDraft(settings.container_resources ?? { cpu_per_card_millis: 0, memory_per_card_bytes: 0 }); setError(""); }
    catch (err) { setError(apiErrorText(tCommon, err)); }
  }, [tCommon]);
  useEffect(() => { void load(); }, [load]);
  const save = async () => {
    if (!draft) return;
    setSaving(true); setSaved(false);
    try { await api.putSetting("container_resources", draft); setError(""); setSaved(true); }
    catch (err) { setError(apiErrorText(tCommon, err)); }
    finally { setSaving(false); }
  };
  const edit = (key: keyof Policy, value: number | null, scale: number) => {
    setDraft((current) => current && { ...current, [key]: value == null ? 0 : Math.round(value * scale) }); setSaved(false);
  };
  return <Card id="container-resources">
    <CardHeader><CardTitle>{t("containerResources.title")}</CardTitle><CardDescription>{t("containerResources.help")}</CardDescription>
      <CardAction><Button disabled={!admin || !draft || saving} onClick={() => void save()}>{t("common.save")}</Button></CardAction>
    </CardHeader>
    <CardContent className="flex flex-col gap-3">
      {error && <Notice tone="danger" title={error} action={<Button variant="tertiary" onClick={() => void load()}>{tCommon("actions.retry")}</Button>} />}
      {!draft && !error && <span role="status">{t("containerResources.loading")}</span>}
      {saved && <span role="status">{t("containerResources.saved")}</span>}
      <div className="grid gap-3 sm:grid-cols-2">
        <label className="flex flex-col gap-1">{t("containerResources.cpu")}<NumberInput disabled={!admin || !draft} aria-label={t("containerResources.cpu")} value={draft ? draft.cpu_per_card_millis / 1000 : null} onChange={(value) => edit("cpu_per_card_millis", value, 1000)} /></label>
        <label className="flex flex-col gap-1">{t("containerResources.memory")}<NumberInput disabled={!admin || !draft} aria-label={t("containerResources.memory")} value={draft ? draft.memory_per_card_bytes / 2 ** 30 : null} onChange={(value) => edit("memory_per_card_bytes", value, 2 ** 30)} /></label>
      </div>
    </CardContent>
  </Card>;
}
