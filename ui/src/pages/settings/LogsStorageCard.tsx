import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api } from "../../api";
import { apiErrorText } from "../../apiError";
import { OutboundHostAccess, useOutboundHostAccess } from "../../components/OutboundHostAccess";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Container, ContainerBody, ContainerHeader } from "../../components/ui/container";
import { Input } from "../../components/ui/input";
import { useIsAdmin } from "../../components/useIsAdmin";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";
import { message } from "../../ui-kit/feedback";
import type { LogsStorage } from "../../logsStorageApi";

/** LOGS_STORAGE_ANCHOR is the fragment links to this card use (/settings#logs-storage). */
export const LOGS_STORAGE_ANCHOR = "logs-storage";

type State = { key: "healthy" | "degraded" | "broken"; badge: "success" | "warning" | "danger" };

/**
 * LogsStorageCard sets where the logs live. VictoriaLogs is the only log
 * store (ADR 0086): saving the address retargets every write and read at
 * once; there is no switch and no local fallback. Stored header secrets
 * are kept by sending their names with no value, the same way the metrics
 * storage and trace export settings are updated.
 */
export default function LogsStorageCard() {
  const { t } = useTranslation("settings");
  const { t: tc } = useTranslation("common");
  const isAdmin = useIsAdmin();
  const [current, setCurrent] = useState<LogsStorage>();
  const [endpoint, setEndpoint] = useState("");
  const [loadError, setLoadError] = useState("");
  const [saving, setSaving] = useState(false);
  const outboundAccess = useOutboundHostAccess([endpoint], isAdmin && !!current);

  const load = useCallback(
    () =>
      api
        .logsStorage()
        .then(
          (storage) => {
            setCurrent(storage);
            setEndpoint(storage.endpoint);
            setLoadError("");
          },
          (error: unknown) => setLoadError(apiErrorText(tc, error)),
        ),
    [tc],
  );
  useEffect(() => {
    void load();
  }, [load]);

  const save = async () => {
    if (!current) return;
    setSaving(true);
    try {
      await outboundAccess.authorize();
      const saved = await api.updateLogsStorage({
        endpoint: endpoint.trim(),
        // A header without a value keeps the secret already stored on the server.
        headers: current.headers.map((header) => ({ name: header.name, value: null })),
      });
      setCurrent(saved);
      setEndpoint(saved.endpoint);
      message.success(t("logsStorage.saved"));
    } catch (error) {
      message.error(apiErrorText(tc, error));
    } finally {
      setSaving(false);
    }
  };

  const status = current?.status;
  let state: State = { key: "healthy", badge: "success" };
  if (status?.setting_error) state = { key: "broken", badge: "danger" };
  else if (status?.degraded) state = { key: "degraded", badge: "warning" };
  const editable = isAdmin && !!current;

  return (
    <Container id={LOGS_STORAGE_ANCHOR}>
      <ContainerHeader>
        <span className="inline-flex items-center gap-1 font-semibold">
          {t("logsStorage.title")}
          <HelpTip content={t("logsStorage.descriptionHelp")} label={t("logsStorage.helpLabel")} />
        </span>
        <span className="inline-flex items-center gap-2">
          {current && <Badge status={state.badge}>{t(`logsStorage.state.${state.key}`)}</Badge>}
          <Button size="sm" variant="primary" loading={saving} disabled={!editable} onClick={() => void save()}>
            {t("common.save")}
          </Button>
        </span>
      </ContainerHeader>
      <ContainerBody>
        <p className="mb-3 text-label text-fg-muted">{t("logsStorage.description")}</p>
        {loadError && (
          <Notice tone="danger" title={loadError} action={<Button size="sm" variant="secondary" onClick={() => void load()}>{tc("actions.retry")}</Button>} />
        )}
        {!isAdmin && <p className="mb-2 text-label text-fg-muted">{t("logsStorage.adminOnly")}</p>}
        {status?.setting_error && <Notice tone="danger" title={t("logsStorage.settingError")}>{status.setting_error}</Notice>}
        {status?.degraded && (
          <Notice tone="warning" title={t("logsStorage.degraded")}>
            {t("logsStorage.degradedCounts", { spooled: status.spooled })}
          </Notice>
        )}
        <label className="flex flex-col gap-1">
          <span>{t("logsStorage.endpoint")}</span>
          <Input
            aria-label={t("logsStorage.endpoint")}
            value={endpoint}
            disabled={!editable}
            placeholder="http://127.0.0.1:19429"
            onChange={(event) => setEndpoint(event.target.value)}
          />
        </label>
        <OutboundHostAccess access={outboundAccess} />
        {status && (
          <div className="mt-3 flex flex-col gap-1 rounded-lg border border-border p-3 text-label">
            <span className="font-medium">{t("logsStorage.status")}</span>
            <span>{status.insert_url ? t("logsStorage.sendingTo", { url: status.insert_url }) : t("logsStorage.notSending")}</span>
            <span>
              {t("logsStorage.counts", {
                appended: status.appended,
                spooled: status.spooled,
                replayed: status.replayed,
                dropped: status.dropped,
              })}
            </span>
          </div>
        )}
      </ContainerBody>
    </Container>
  );
}
