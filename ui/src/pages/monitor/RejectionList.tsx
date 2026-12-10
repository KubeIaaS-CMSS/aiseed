import dayjs from "dayjs";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import type { MonitorRejection } from "../../monitorRequestsApi";

function caller(r: MonitorRejection, t: TFunction): string {
  const key = r.api_key_name || (r.api_key_id ? `#${r.api_key_id}` : t("lookup.rejection.unknownKey"));
  const user = r.user_id ? `#${r.user_id}` : t("lookup.rejection.unknownUser");
  return t("lookup.rejection.caller", { key, user });
}

// RejectionList shows pre-routing refusals as facts, not as request phases.
// It deliberately does not reuse RequestRow: a refusal has no replica, time
// split, body size, or token count to display.
export default function RejectionList({ rejections, label }: { rejections: MonitorRejection[]; label: string }) {
  const { t } = useTranslation("monitoring");
  return (
    <div role="list" aria-label={label} className="monitor-rejection-list">
      {rejections.map((r) => (
        <div key={r.id} role="listitem" className="monitor-rejection-row">
          <div className="monitor-rejection-head">
            <span>{t(`lookup.rejection.stage.${r.stage}`)}</span>
            <span>HTTP {r.status}</span>
            <code className="monitor-rejection-code">{r.code}</code>
          </div>
          <div className="monitor-rejection-meta">
            <span>{t("lookup.rejection.time", { time: dayjs(r.received_ms).format("MM-DD HH:mm:ss") })}</span>
            <span className="monitor-rejection-path">{r.path}</span>
            <span>{t(`lookup.rejection.source.${r.source}`)}</span>
            <span>{caller(r, t)}</span>
            <span>{t("lookup.rejection.weight", { count: r.weight })}</span>
          </div>
        </div>
      ))}
    </div>
  );
}
