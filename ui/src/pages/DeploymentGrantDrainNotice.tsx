import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Deployment } from "../api";
import { resumeDeploymentScheduling } from "../api/client/platform";
import { apiErrorText } from "../apiError";
import { Button } from "../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../components/ui/dialog";
import { Input } from "../components/ui/input";
import { Notice } from "../ui-kit/Notice";
import DeploymentDetailNotice from "./DeploymentDetailNotice";

export default function DeploymentGrantDrainNotice({ dep, onChanged }: { dep: Deployment; onChanged: () => void }) {
  const { t } = useTranslation("deployments");
  const { t: tc } = useTranslation("common");
  const [open, setOpen] = useState(false);
  const [reason, setReason] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const request = useRef<AbortController | null>(null);
  useEffect(() => () => request.current?.abort(), []);
  const status = dep.grant_drain;
  const tenantID = status?.resume_tenant_id;
  const submit = async () => {
    if (!tenantID || !reason.trim() || request.current) return;
    const current = new AbortController();
    request.current = current;
    setBusy(true);
    setError("");
    try {
      await resumeDeploymentScheduling(tenantID, dep.id, reason.trim(), current.signal);
      if (current.signal.aborted) return;
      setOpen(false);
      onChanged();
    } catch (err) {
      if (!current.signal.aborted) setError(apiErrorText(tc, err));
    } finally {
      request.current = null;
      if (!current.signal.aborted) setBusy(false);
    }
  };
  return <>
    {status && <DeploymentDetailNotice type="warning" message={t("grantDrain.title")}
      description={t("grantDrain.status", { draining: status.draining, pending: status.pending_cleanup })}
      action={tenantID && <Button onClick={() => { setReason(""); setError(""); setOpen(true); }}>{t("grantDrain.resume")}</Button>} />}
    <Dialog open={open && !!tenantID} onOpenChange={next => { if (!next && !request.current) setOpen(false); }}>
      <DialogContent closeButtonLabel={tc("actions.close")} closeButtonDisabled={busy}>
        <DialogHeader><DialogTitle>{t("grantDrain.resume")}</DialogTitle></DialogHeader>
        <form onSubmit={event => { event.preventDefault(); void submit(); }}>
          {error && <Notice tone="danger" role="alert" title={error} />}
          <label className="flex flex-col gap-2">
            {t("grantDrain.reason")}
            <Input required disabled={busy} value={reason} onChange={event => setReason(event.target.value)} />
          </label>
          <DialogFooter>
            <Button type="button" variant="secondary" disabled={busy} onClick={() => setOpen(false)}>{tc("actions.cancel")}</Button>
            <Button type="submit" disabled={busy || !tenantID || !reason.trim()}>{t("grantDrain.resume")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  </>;
}
