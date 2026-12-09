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
import { Segmented } from "../../ui-kit/Segmented";
import { message } from "../../ui-kit/feedback";
import type { LogsStorage, StorageMode } from "../../logsStorageApi";

/** LOGS_STORAGE_ANCHOR is the fragment links to this card use (/settings#logs-storage). */
export const LOGS_STORAGE_ANCHOR = "logs-storage";

type State = { key: "healthy" | "degraded" | "broken"; badge: "success" | "warning" | "danger" };
type DraftMode = Exclude<StorageMode, "config">;

/**
 * LogsStorageCard sets where the logs live. VictoriaLogs is the only log
 * store (ADR 0086): saving the address retargets every write and read at
 * once. The bundled child process is addressed by mode, never by a loopback
 * URL in the UI. Stored header secrets are kept by sending their names with
 * no value, the same way the metrics storage setting is updated.
 */
export default function LogsStorageCard() {
  const { t } = useTranslation("settings");
  const { t: tc } = useTranslation("common");
  const isAdmin = useIsAdmin();
  const [current, setCurrent] = useState<LogsStorage>();
  const [mode, setMode] = useState<DraftMode>();
  const [endpoint, setEndpoint] = useState("");
  const [loadError, setLoadError] = useState("");
  const [saving, setSaving] = useState(false);
  const outboundAccess = useOutboundHostAccess([mode === "external" ? endpoint : ""], isAdmin && mode === "external");

  const load = useCallback(
    () =>
      api
        .logsStorage()
        .then(
          (storage) => {
            setCurrent(storage);
            setMode(storage.mode === "local" ? "local" : "external");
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
    if (!current || !mode) return;
    setSaving(true);
    try {
      await outboundAccess.authorize();
      const saved = await api.updateLogsStorage({
        mode,
        endpoint: endpoint.trim(),
        // A header without a value keeps the secret already stored on the server.
        headers: current.headers.map((header) => ({ name: header.name, value: null })),
      });
      setCurrent(saved);
      setMode(saved.mode === "local" ? "local" : "external");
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
  const selectedMode = mode ?? (current?.mode === "local" ? "local" : "external");
  const modeChanged = !!current && !!mode && mode !== current.mode;
  const editable = isAdmin && !!current && (mode === "local" || mode === "external");
  const modeOptions = (["local", "external"] as DraftMode[]).map((value) => ({
    value,
    label: t(`logsStorage.mode.${value}`),
    disabled: !isAdmin,
  }));
  const inheritedConfig = current?.mode === "config";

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
        {inheritedConfig && (
          <Notice tone="info" title={t("logsStorage.configSource")}>
            <p>{t("logsStorage.configEndpoint", { url: current.endpoint })}</p>
            <p>{t("logsStorage.configTakeover")}</p>
          </Notice>
        )}
        <div className="mb-3 flex flex-col gap-1">
          <span>{t("logsStorage.modeLabel")}</span>
          <Segmented
            label={t("logsStorage.modeLabel")}
            value={selectedMode}
            onChange={(value) => setMode(value as DraftMode)}
            options={modeOptions}
          />
        </div>
        {modeChanged && <Notice tone="warning" title={t("logsStorage.switchNotice")} />}
        {mode === "external" && (
          <label className="flex flex-col gap-1">
            <span>{t("logsStorage.endpoint")}</span>
            <Input
              aria-label={t("logsStorage.endpoint")}
              value={endpoint}
              disabled={!editable}
              placeholder="https://victorialogs.example.com"
              onChange={(event) => setEndpoint(event.target.value)}
            />
          </label>
        )}
        <OutboundHostAccess access={outboundAccess} />
        {status && (
          <div className="mt-3 flex flex-col gap-1 rounded-lg border border-border p-3 text-label">
            <span className="font-medium">{t("logsStorage.status")}</span>
            {(current?.mode === "external" || inheritedConfig) && selectedMode === "external" && status.insert_url ? (
              <span>{t("logsStorage.sendingTo", { url: status.insert_url })}</span>
            ) : (
              <span>{t("logsStorage.modeStatus", { mode: t(`logsStorage.mode.${selectedMode}`) })}</span>
            )}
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
