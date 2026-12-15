import { useId, useRef, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { api, type ApiKey } from "../../api";
import { APIError, apiErrorText } from "../../apiError";
import { Alert, AlertTitle } from "../../components/ui/alert";
import { Button } from "../../components/ui/button";
import { Checkbox } from "../../components/ui/checkbox";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { toast } from "../../components/ui/toast";
import TokenExpiryInput, { defaultTokenExpiry, expiryTimestamp, hasTokenExpiryDate, tokenExpiryProblem, tokenExpiryRange } from "./TokenExpiryInput";

export default function KeyRenewalModal({ apiKey, onClose, onRefresh }: {
  apiKey: ApiKey;
  onClose: () => void;
  onRefresh: () => void;
}) {
  const { t } = useTranslation("apikeys");
  const { t: tc } = useTranslation("common");
  const policy = apiKey.actions?.renew_expiry;
  const range = tokenExpiryRange(policy);
  const restoring = policy?.requires_confirmation ?? false;
  const id = useId();
  const [expiry, setExpiry] = useState(() => range ? defaultTokenExpiry(range) : { mode: "date" as const });
  const [dateError, setDateError] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [stale, setStale] = useState(false);
  const [error, setError] = useState("");
  const pending = useRef(false);
  if (!range) return null;
  const hasDate = hasTokenExpiryDate(range);

  const saved = () => {
    toast.success(t("renew.saved"));
    onClose();
    onRefresh();
  };

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (pending.current || stale || !hasDate || (restoring && !confirmed)) return;
    const problem = tokenExpiryProblem(expiry.date, range);
    const deadline = problem ? undefined : expiryTimestamp(expiry);
    if (!deadline) {
      setDateError(t(problem ?? "expiry.required"));
      return;
    }
    pending.current = true;
    setError("");
    setSubmitting(true);
    try {
      await api.renewApiKey(apiKey.prefix, deadline, restoring);
      saved();
    } catch (e) {
      // A transport failure can occur after commit. Reconcile the requested
      // result before suggesting a retry of the state-sensitive mutation.
      const uncertain = !(e instanceof APIError) || e.status >= 500 ||
        e.code === "API_KEY_EXPIRY_STATE" || e.code === "API_KEY_EXPIRY_INVALID";
      if (uncertain) {
        try {
          const list = await api.apiKeys();
          const current = list.items.find((key) => key.prefix === apiKey.prefix && key.id === apiKey.id);
          if (current && current.status !== "revoked" && current.expires_at &&
            Date.parse(current.expires_at) === Date.parse(deadline)) {
            saved();
            return;
          }
        } catch {
          setError(t("renew.unconfirmed"));
          return;
        }
      }
      setError(apiErrorText(tc, e));
      if (e instanceof APIError && (e.status === 404 || e.code === "API_KEY_EXPIRY_STATE")) {
        setStale(true);
        onRefresh();
      }
    } finally {
      pending.current = false;
      setSubmitting(false);
    }
  };

  const action = t(restoring ? "renew.restore" : "renew.extend");
  return (
    <Dialog open onOpenChange={(open) => { if (!open && !pending.current) onClose(); }}>
      <DialogContent className="max-h-[calc(100dvh-32px)] overflow-y-auto" closeButtonDisabled={submitting} closeButtonLabel={tc("actions.close")}>
        <form noValidate onSubmit={submit}>
          <DialogHeader className="pe-8">
            <DialogTitle className="break-words">{t("renew.title", { action, name: apiKey.name })}</DialogTitle>
          </DialogHeader>
          {hasDate ? <TokenExpiryInput range={range} dateOnly id={id} value={expiry} disabled={submitting}
            aria-invalid={!!dateError} aria-describedby={dateError ? `${id}-error` : undefined}
            onChange={(value) => { setExpiry(value); setDateError(""); }} /> :
            <Alert status="info"><AlertTitle>{t("renew.noDate")}</AlertTitle></Alert>}
          {dateError && <p id={`${id}-error`} role="alert" className="mt-1 text-label text-fg-danger">{dateError}</p>}
          {restoring && <label className="mt-4 flex items-start gap-2 text-body">
            <Checkbox checked={confirmed} onCheckedChange={setConfirmed} disabled={submitting} />
            <span>{t("renew.confirm")}</span>
          </label>}
          {error && <Alert className="mt-2" status="danger"><AlertTitle>{error}</AlertTitle></Alert>}
          <DialogFooter className="flex-wrap">
            <Button type="button" variant="ghost" disabled={submitting} onClick={onClose}>{t("actions.cancel")}</Button>
            <Button type="submit" loading={submitting} disabled={stale || !hasDate || (restoring && !confirmed)}>{action}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
