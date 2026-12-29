import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type TenantGrant } from "../api";
import { apiErrorText } from "../apiError";
import { Button } from "../components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "../components/ui/dialog";
import { Notice } from "../ui-kit/Notice";
import { Spinner } from "../ui-kit/Spinner";

export default function GrantRevocationDialog({ grant, onClose, onRevoked }: {
  grant: TenantGrant; onClose: () => void; onRevoked: () => void;
}) {
  const { t } = useTranslation("tenant");
  const { t: tc } = useTranslation("common");
  const [impact, setImpact] = useState<Awaited<ReturnType<typeof api.previewTenantGrantRevocation>>>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const { resource_type: type, resource_id: id } = grant;
  useEffect(() => {
    const request = new AbortController();
    void api.previewTenantGrantRevocation(type, id, request.signal).then(result => {
      if (!request.signal.aborted) setImpact(result);
    }, err => {
      if (!request.signal.aborted) setError(apiErrorText(tc, err));
    });
    return () => request.abort();
  }, [type, id, tc]);
  const revoke = async () => {
    setBusy(true);
    setError("");
    try {
      await api.revokeTenantGrant(type, id);
      onRevoked();
    } catch (err) {
      setError(apiErrorText(tc, err));
      setBusy(false);
    }
  };
  return <Dialog open onOpenChange={next => { if (!next && !busy) onClose(); }}>
    <DialogContent closeButtonLabel={tc("actions.close")} closeButtonDisabled={busy}>
      <DialogHeader>
        <DialogTitle>{t("management.revokeGrant")}</DialogTitle>
        <DialogDescription>{type} · {id}</DialogDescription>
      </DialogHeader>
      {error && <Notice tone="danger" role="alert" title={error} />}
      {!impact && !error && <Spinner label={t("management.loading")} />}
      {impact && <>
        <p>{t("management.grantRevocationImpact", { deployments: impact.deployments.length, instances: impact.instances })}</p>
        {impact.deployments.length > 0 && <ul className="max-h-60 overflow-auto break-words">
          {impact.deployments.map(dep => <li key={dep.id}>{dep.name}</li>)}
        </ul>}
        <p>{t("management.grantRevocationEffect")}</p>
      </>}
      <DialogFooter>
        <Button variant="secondary" disabled={busy} onClick={onClose}>{tc("actions.cancel")}</Button>
        <Button variant="destructive" disabled={busy || !impact} onClick={() => void revoke()}>{t("management.confirmGrantRevocation")}</Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>;
}
