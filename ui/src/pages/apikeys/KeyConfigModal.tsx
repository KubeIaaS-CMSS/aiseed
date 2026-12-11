import { useRef, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { api, type ApiKey, type ApiKeyScope } from "../../api";
import { apiErrorText } from "../../apiError";
import { Alert, AlertTitle } from "../../components/ui/alert";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Field, FieldDescription, FieldError, FieldLabel } from "../../components/ui/field";
import { toast } from "../../components/ui/toast";
import { NumberInput } from "../../ui-kit/NumberInput";
import { KeyScopeInput, scopeRequest } from "./KeyScope";

/**
 * KeyConfigModal edits everything a live key exposes besides its lifetime: the
 * model services it may call and, for administrators, its admission limits.
 * The two are separate writes, so one landing while the other fails leaves the
 * dialog open with the error; saving again rewrites both.
 */
export function KeyConfigModal({ apiKey, onClose, onSaved }: { apiKey: ApiKey; onClose: () => void; onSaved: () => void }) {
  const { t } = useTranslation("apikeys");
  const { t: tc } = useTranslation("common");
  // The list omits actions when it cannot say; a key without them keeps the
  // pre-actions rule, where only an unrevoked key was editable.
  const canEditScope = apiKey.actions ? apiKey.actions.edit_scope !== false : !apiKey.revoked_at;
  const canEditAdmission = apiKey.actions?.edit_admission === true;
  const [scope, setScope] = useState<ApiKeyScope>({ all_deployments: apiKey.all_deployments, deployment_ids: apiKey.deployments.map((d) => d.id) });
  const [maxConcurrent, setMaxConcurrent] = useState<number | null>(apiKey.max_concurrent ?? 0);
  const [maxRPM, setMaxRPM] = useState<number | null>(apiKey.max_rpm ?? 0);
  const [scopeError, setScopeError] = useState("");
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const pending = useRef(false);

  const save = async (event: FormEvent) => {
    event.preventDefault();
    if (pending.current) return;
    let nextScope: ApiKeyScope | undefined;
    if (canEditScope) {
      if (!scope.all_deployments && scope.deployment_ids.length === 0) {
        setScopeError(t("scope.required"));
        return;
      }
      nextScope = scopeRequest(scope);
    }
    // Admission limits are optional; blank means no limit (0).
    const mc = maxConcurrent ?? 0;
    const rpm = maxRPM ?? 0;
    if (canEditAdmission && (!Number.isInteger(mc) || !Number.isInteger(rpm) || mc < 0 || rpm < 0)) {
      toast.error(t("admission.invalid"));
      return;
    }
    pending.current = true;
    setError("");
    setSaving(true);
    try {
      if (nextScope) await api.setApiKeyScope(apiKey.prefix, nextScope);
      if (canEditAdmission) await api.setApiKeyAdmission(apiKey.prefix, mc, rpm);
      toast.success(t("config.saved"));
      onSaved();
    } catch (e) {
      setError(apiErrorText(tc, e));
    } finally {
      pending.current = false;
      setSaving(false);
    }
  };

  return (
    <Dialog open onOpenChange={(open) => { if (!open && !pending.current) onClose(); }}>
      <DialogContent closeButtonDisabled={saving} closeButtonLabel={tc("actions.close")}>
        <form noValidate onSubmit={save}>
          <DialogHeader className="pe-8">
            <DialogTitle className="break-words">{t("config.title", { name: apiKey.name })}</DialogTitle>
          </DialogHeader>
          <div className="flex flex-col gap-4 py-2">
            {canEditScope && (
              <Field invalid={!!scopeError}>
                <FieldLabel>{t("scope.label")}</FieldLabel>
                <KeyScopeInput value={scope} onChange={(next) => { setScope(next); setScopeError(""); }} />
                <FieldDescription>{t("config.help")}</FieldDescription>
                {scopeError && <FieldError role="alert">{scopeError}</FieldError>}
              </Field>
            )}
            {canEditAdmission && (
              <div className="flex flex-col gap-2">
                <div className="text-body font-medium text-fg-muted">{t("table.admission")}</div>
                <div className="flex gap-3">
                  <label className="flex min-w-0 flex-1 flex-col gap-1">
                    <span className="text-caption text-fg-muted">{t("admission.maxConcurrent")}</span>
                    <NumberInput min={0} value={maxConcurrent} onChange={setMaxConcurrent} />
                  </label>
                  <label className="flex min-w-0 flex-1 flex-col gap-1">
                    <span className="text-caption text-fg-muted">{t("admission.maxRPM")}</span>
                    <NumberInput min={0} value={maxRPM} onChange={setMaxRPM} />
                  </label>
                </div>
                <p className="text-caption text-fg-subtle">{t("admission.hint")}</p>
              </div>
            )}
            {error && <Alert status="danger"><AlertTitle>{error}</AlertTitle></Alert>}
          </div>
          <DialogFooter>
            <Button type="button" variant="ghost" disabled={saving} onClick={onClose}>{t("actions.cancel")}</Button>
            <Button type="submit" loading={saving}>{t("actions.save")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
