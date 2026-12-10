import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type ApiKey } from "../../api";
import { apiErrorText } from "../../apiError";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { toast } from "../../components/ui/toast";
import { Input } from "../../components/ui/input";

export default function KeyAdmissionModal({ apiKey, onClose, onRefresh }: {
  apiKey: ApiKey;
  onClose: () => void;
  onRefresh: () => void;
}) {
  const { t } = useTranslation("apikeys");
  const { t: tc } = useTranslation("common");
  const [maxConcurrent, setMaxConcurrent] = useState(String(apiKey.max_concurrent ?? 0));
  const [maxRPM, setMaxRPM] = useState(String(apiKey.max_rpm ?? 0));
  const [submitting, setSubmitting] = useState(false);

  const save = async () => {
    const mc = parseInt(maxConcurrent, 10);
    const rpm = parseInt(maxRPM, 10);
    if (isNaN(mc) || isNaN(rpm) || mc < 0 || rpm < 0) {
      toast.error(t("admission.invalid"));
      return;
    }
    setSubmitting(true);
    try {
      await api.setApiKeyAdmission(apiKey.prefix, mc, rpm);
      toast.success(t("admission.saved"));
      onRefresh();
      onClose();
    } catch (e) {
      toast.error(apiErrorText(tc, e));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog open onOpenChange={(v) => { if (!v) onClose(); }}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("admission.title", { name: apiKey.name })}</DialogTitle>
        </DialogHeader>
        <div className="flex flex-col gap-4 py-2">
          <label className="flex flex-col gap-1">
            <span className="text-body text-fg-muted">{t("admission.maxConcurrent")}</span>
            <Input type="number" min={0} value={maxConcurrent} onChange={(e) => setMaxConcurrent(e.target.value)} />
          </label>
          <label className="flex flex-col gap-1">
            <span className="text-body text-fg-muted">{t("admission.maxRPM")}</span>
            <Input type="number" min={0} value={maxRPM} onChange={(e) => setMaxRPM(e.target.value)} />
          </label>
          <p className="text-caption text-fg-muted">{t("admission.hint")}</p>
        </div>
        <DialogFooter>
          <Button variant="ghost" onClick={onClose}>{tc("cancel")}</Button>
          <Button onClick={save} disabled={submitting}>{t("admission.save")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
