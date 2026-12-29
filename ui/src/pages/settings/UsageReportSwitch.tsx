import { useState } from "react";
import { Button } from "../../components/ui/button";
import { Switch } from "../../components/ui/switch";
import { HelpTip } from "../../ui-kit/HelpTip";
import { message } from "../../ui-kit/feedback";
import { useTranslation } from "react-i18next";
import { api, type UsageReportStatus } from "../../api";
import { PlatformReasonField } from "../../components/PlatformReasonField";

// UsageReportSwitch is the user experience improvement program inside
// Version and updates: a switch, its name and a hint on hover, styled like
// the automatic update check switch beside it.
export default function UsageReportSwitch() {
  const { t } = useTranslation("settings");
  const { t: common } = useTranslation("common");
  const [status, setStatus] = useState<UsageReportStatus | null>(null);
  const [saving, setSaving] = useState(false);
  const [loading, setLoading] = useState(false);
  const [reason, setReason] = useState("");

  const load = async () => {
    if (!reason.trim() || loading) return;
    setLoading(true);
    try {
      setStatus(await api.usageReport(reason.trim()));
    } catch (err) {
      void message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  };

  const toggle = async (enabled: boolean) => {
    setSaving(true);
    try {
      setStatus(await api.setUsageReport(enabled, reason.trim()));
      void message.success(t("usageReport.saved"));
    } catch (err) {
      void message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  };
  const hint = status?.editable ? t("usageReport.hint") : `${t("usageReport.hint")} ${t("usageReport.readOnly")}`;
  return (
    <div className="grid gap-2">
      <PlatformReasonField value={reason} onChange={setReason} disabled={loading || saving} />
      <Button type="button" className="w-fit" size="sm" variant="secondary" loading={loading}
        disabled={!reason.trim() || saving} onClick={() => void load()}>
        {common("actions.refresh")}
      </Button>
      {status && <div className="inline-flex items-center gap-2">
        <Switch id="usage-report-enabled" label={t("usageReport.title")} className="p-0" checked={status.enabled}
          aria-busy={saving} disabled={loading || saving || !reason.trim() || !status.editable} onCheckedChange={value => void toggle(value)} />
        <HelpTip content={hint} />
      </div>}
    </div>
  );
}
