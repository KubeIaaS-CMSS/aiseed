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
import type { MetricsForward, StorageMode } from "../../metricsForwardApi";

/** METRICS_FORWARD_ANCHOR is the fragment links to this card use (/settings#metrics-forward). */
export const METRICS_FORWARD_ANCHOR = "metrics-forward";

type State = { key: "healthy" | "degraded" | "broken"; badge: "success" | "warning" | "danger" };
type DraftMode = Exclude<StorageMode, "config">;

/**
 * MetricsForwardCard sets where the metrics live. VictoriaMetrics is the
 * only metrics store (ADR 0085): saving the address retargets every write
 * and read at once. The bundled child process is addressed by mode, never by
 * a loopback URL in the UI.
 * Stored header secrets are kept by sending their names with no value, the
 * same way the trace export setting is updated.
 */
export default function MetricsForwardCard() {
  const { t } = useTranslation("settings");
  const { t: tc } = useTranslation("common");
  const isAdmin = useIsAdmin();
  const [current, setCurrent] = useState<MetricsForward>();
  const [mode, setMode] = useState<DraftMode>();
  const [endpoint, setEndpoint] = useState("");
  const [loadError, setLoadError] = useState("");
  const [saving, setSaving] = useState(false);
  const outboundAccess = useOutboundHostAccess([mode === "external" ? endpoint : ""], isAdmin && mode === "external");

  const load = useCallback(
    () =>
      api
        .metricsForward()
        .then(
          (forward) => {
            setCurrent(forward);
            setMode(forward.mode === "local" ? "local" : "external");
            setEndpoint(forward.endpoint);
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
      const saved = await api.updateMetricsForward({
        mode,
        endpoint: endpoint.trim(),
        // A header without a value keeps the secret already stored on the server.
        headers: current.headers.map((header) => ({ name: header.name, value: null })),
      });
      setCurrent(saved);
      setMode(saved.mode === "local" ? "local" : "external");
      setEndpoint(saved.endpoint);
      message.success(t("metricsForward.saved"));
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
    label: t(`metricsForward.mode.${value}`),
    disabled: !isAdmin,
  }));
  const inheritedConfig = current?.mode === "config";

  return (
    <Container id={METRICS_FORWARD_ANCHOR}>
      <ContainerHeader>
        <span className="inline-flex items-center gap-1 font-semibold">
          {t("metricsForward.title")}
          <HelpTip content={t("metricsForward.descriptionHelp")} label={t("metricsForward.helpLabel")} />
        </span>
        <span className="inline-flex items-center gap-2">
          {current && <Badge status={state.badge}>{t(`metricsForward.state.${state.key}`)}</Badge>}
          <Button size="sm" variant="primary" loading={saving} disabled={!editable} onClick={() => void save()}>
            {t("common.save")}
          </Button>
        </span>
      </ContainerHeader>
      <ContainerBody>
        <p className="mb-3 text-label text-fg-muted">{t("metricsForward.description")}</p>
        {loadError && (
          <Notice tone="danger" title={loadError} action={<Button size="sm" variant="secondary" onClick={() => void load()}>{tc("actions.retry")}</Button>} />
        )}
        {!isAdmin && <p className="mb-2 text-label text-fg-muted">{t("metricsForward.adminOnly")}</p>}
        {status?.setting_error && <Notice tone="danger" title={t("metricsForward.settingError")}>{status.setting_error}</Notice>}
        {status?.degraded && (
          <Notice tone="warning" title={t("metricsForward.degraded")}>
            {t("metricsForward.degradedCounts", { spooled: status.spooled })}
          </Notice>
        )}
        {inheritedConfig && (
          <Notice tone="info" title={t("metricsForward.configSource")}>
            <p>{t("metricsForward.configEndpoint", { url: current.endpoint })}</p>
            <p>{t("metricsForward.configTakeover")}</p>
          </Notice>
        )}
        <div className="mb-3 flex flex-col gap-1">
          <span>{t("metricsForward.modeLabel")}</span>
          <Segmented
            label={t("metricsForward.modeLabel")}
            value={selectedMode}
            onChange={(value) => setMode(value as DraftMode)}
            options={modeOptions}
          />
        </div>
        {modeChanged && <Notice tone="warning" title={t("metricsForward.switchNotice")} />}
        {mode === "external" && (
          <label className="flex flex-col gap-1">
            <span>{t("metricsForward.endpoint")}</span>
            <Input
              aria-label={t("metricsForward.endpoint")}
              value={endpoint}
              disabled={!editable}
              placeholder="https://victoriametrics.example.com"
              onChange={(event) => setEndpoint(event.target.value)}
            />
          </label>
        )}
        <OutboundHostAccess access={outboundAccess} />
        {status && (
          <div className="mt-3 flex flex-col gap-1 rounded-lg border border-border p-3 text-label">
            <span className="font-medium">{t("metricsForward.status")}</span>
            {(current?.mode === "external" || inheritedConfig) && selectedMode === "external" && status.import_url ? (
              <span>{t("metricsForward.sendingTo", { url: status.import_url })}</span>
            ) : (
              <span>{t("metricsForward.modeStatus", { mode: t(`metricsForward.mode.${selectedMode}`) })}</span>
            )}
            <span>
              {t("metricsForward.counts", {
                forwarded: status.forwarded,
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
