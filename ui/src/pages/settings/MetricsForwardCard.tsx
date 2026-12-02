import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import dayjs from "dayjs";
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
import type { MetricsForward } from "../../metricsForwardApi";

/** METRICS_FORWARD_ANCHOR is the fragment links to this card use (/settings#metrics-forward). */
export const METRICS_FORWARD_ANCHOR = "metrics-forward";

type State = { key: "on" | "off" | "failing" | "broken"; badge: "success" | "neutral" | "warning" | "danger" };

function when(ms: number | null): string {
  return ms == null ? "—" : dayjs(ms).format("YYYY-MM-DD HH:mm:ss");
}

/**
 * MetricsForwardCard sets where a copy of the ingested metrics goes. Saving
 * the address enables forwarding at once; the local SQLite store stays the
 * primary copy. Stored header secrets are kept by sending their names with no
 * value, the same way the trace export setting is updated.
 */
export default function MetricsForwardCard() {
  const { t } = useTranslation("settings");
  const { t: tc } = useTranslation("common");
  const isAdmin = useIsAdmin();
  const [current, setCurrent] = useState<MetricsForward>();
  const [endpoint, setEndpoint] = useState("");
  const [loadError, setLoadError] = useState("");
  const [saving, setSaving] = useState(false);
  const outboundAccess = useOutboundHostAccess([endpoint], isAdmin && !!current);

  const load = useCallback(
    () =>
      api
        .metricsForward()
        .then(
          (forward) => {
            setCurrent(forward);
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

  const save = async (enabled: boolean) => {
    if (!current) return;
    setSaving(true);
    try {
      await outboundAccess.authorize();
      const saved = await api.updateMetricsForward({
        enabled,
        endpoint: endpoint.trim(),
        // A header without a value keeps the secret already stored on the server.
        headers: current.headers.map((header) => ({ name: header.name, value: null })),
      });
      setCurrent(saved);
      setEndpoint(saved.endpoint);
      message.success(t(enabled ? "metricsForward.saved" : "metricsForward.stopped"));
    } catch (error) {
      message.error(apiErrorText(tc, error));
    } finally {
      setSaving(false);
    }
  };

  const status = current?.status;
  let state: State = { key: "off", badge: "neutral" };
  if (status?.setting_error) state = { key: "broken", badge: "danger" };
  else if (status?.active && status.last_error && (status.last_error_at ?? 0) > (status.last_forward_at ?? 0)) state = { key: "failing", badge: "warning" };
  else if (status?.active) state = { key: "on", badge: "success" };
  const editable = isAdmin && !!current;

  return (
    <Container id={METRICS_FORWARD_ANCHOR}>
      <ContainerHeader>
        <span className="inline-flex items-center gap-1 font-semibold">
          {t("metricsForward.title")}
          <HelpTip content={t("metricsForward.descriptionHelp")} label={t("metricsForward.helpLabel")} />
        </span>
        <span className="inline-flex items-center gap-2">
          {current && <Badge status={state.badge}>{t(`metricsForward.state.${state.key}`)}</Badge>}
          {editable && status?.active && (
            <Button size="sm" variant="ghost" loading={saving} onClick={() => void save(false)}>{t("metricsForward.stop")}</Button>
          )}
          <Button size="sm" variant="primary" loading={saving} disabled={!editable || endpoint.trim() === ""} onClick={() => void save(true)}>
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
        <label className="flex flex-col gap-1">
          <span>{t("metricsForward.endpoint")}</span>
          <Input
            aria-label={t("metricsForward.endpoint")}
            value={endpoint}
            disabled={!editable}
            placeholder="http://127.0.0.1:8428"
            onChange={(event) => setEndpoint(event.target.value)}
          />
        </label>
        <OutboundHostAccess access={outboundAccess} />
        {status && (
          <div className="mt-3 flex flex-col gap-1 rounded-lg border border-border p-3 text-label">
            <span className="font-medium">{t("metricsForward.status")}</span>
            <span>{status.active ? t("metricsForward.sendingTo", { url: status.import_url }) : t("metricsForward.notSending")}</span>
            <span>
              {t("metricsForward.counts", {
                forwarded: status.forwarded,
                dropped: status.dropped,
                failed: status.failed,
                queued: status.queued,
              })}
            </span>
            <span>{t("metricsForward.lastForward")}: {when(status.last_forward_at)}</span>
            {status.last_error && <span className="text-fg-danger">{t("metricsForward.lastError")}: {when(status.last_error_at)} {status.last_error}</span>}
          </div>
        )}
      </ContainerBody>
    </Container>
  );
}
