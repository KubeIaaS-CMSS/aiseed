import { Tooltip, Typography } from "antd";
import { useTranslation } from "react-i18next";
import type { LogsBucket } from "../api";
import { formatTimeSec } from "../i18n/datetime";
import { colors as themeColors } from "../theme/tokens";

// One color per severity (ADR 0086 decision 4: platform tokens, so the
// dark theme follows), stacked worst-on-top like the two-color form was —
// a red cap still reads "spike of errors" at a glance, while warn's trend
// is no longer invisible inside "everything else".
const LEVEL_STACK: Array<{ key: string; color: string; label: string }> = [
  { key: "fatal", color: themeColors.danger, label: "fatal" },
  { key: "error", color: themeColors.dangerText, label: "error" },
  { key: "warn", color: themeColors.warning, label: "warn" },
  { key: "info", color: "#5b8ff0", label: "info" },
  { key: "debug", color: themeColors.muted, label: "debug" },
];
// Rows the classifier never stamped count as unknown: real traffic, no
// color of their own, stacked under the named levels.
const UNKNOWN_COLOR = "#d3d1c7";

// LogsHistogram draws log volume per time bucket, error/fatal stacked in red
// over everything else in blue. With onPick each bar is a button that hands
// back its bucket start, so the page can narrow its window to it.
export default function LogsHistogram({ buckets, onPick }: { buckets: LogsBucket[]; onPick?: (startMS: number) => void }) {
  const { t } = useTranslation("logs");
  if (!buckets.length) return null;
  const oldestFirst = [...buckets].sort((a, b) => a.start_ms - b.start_ms);
  // Lines without a parsed level (old agents predate classification) count
  // toward the blue volume: they are real traffic, just unstamped.
  const levelTotal = (b: LogsBucket, keys: string[]) => keys.reduce((sum, k) => sum + (b.counts[k] ?? 0), 0);
  const totals = oldestFirst.map((b) => {
    const known = levelTotal(b, ["info", "warn", "debug", "error", "fatal"]);
    const unknown = Object.entries(b.counts).reduce((sum, [k, n]) => (["info", "warn", "debug", "error", "fatal"].includes(k) ? sum : sum + n), 0);
    return known + unknown;
  });
  const named = new Set(LEVEL_STACK.map((l) => l.key));
  const max = Math.max(...totals, 1);
  return (
    <div style={{ marginBottom: 12 }} data-testid="logs-histogram">
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        {t("histogram.caption")}
      </Typography.Text>
      <ul data-part="legend" style={{ display: "flex", gap: 12, margin: "4px 0 0", padding: 0, listStyle: "none", fontSize: 12 }}>
        {LEVEL_STACK.map((l) => (
          <li key={l.key} style={{ display: "flex", alignItems: "center", gap: 4 }}>
            <span aria-hidden="true" style={{ width: 10, height: 10, borderRadius: 2, background: l.color }} />
            {t(`histogram.legend.${l.key}`, l.label)}
          </li>
        ))}
        <li style={{ display: "flex", alignItems: "center", gap: 4 }}>
          <span aria-hidden="true" style={{ width: 10, height: 10, borderRadius: 2, background: UNKNOWN_COLOR }} />
          {t("histogram.legend.other")}
        </li>
      </ul>
      <div style={{ display: "flex", alignItems: "flex-end", gap: 2, height: 64, marginTop: 6 }}>
        {oldestFirst.map((b, i) => {
          let stacked = 0;
          const parts = LEVEL_STACK.map((l) => {
            const n = b.counts[l.key] ?? 0;
            stacked += n;
            return { color: l.color, n };
          });
          const unknown = Object.entries(b.counts).reduce((sum, [k, n]) => (named.has(k) ? sum : sum + n), 0);
          stacked += unknown;
          parts.push({ color: UNKNOWN_COLOR, n: unknown });
          return (
            <Tooltip key={b.start_ms} title={`${formatTimeSec(b.start_ms)} · ${totals[i]}`}>
              <div
                role={onPick ? "button" : "img"}
                tabIndex={onPick ? 0 : undefined}
                aria-label={`${formatTimeSec(b.start_ms)} ${totals[i]}`}
                onClick={() => onPick?.(b.start_ms)}
                onKeyDown={(e) => {
                  if (onPick && (e.key === "Enter" || e.key === " ")) {
                    e.preventDefault();
                    onPick(b.start_ms);
                  }
                }}
                style={{ flex: 1, height: `${Math.max((totals[i] / max) * 100, 3)}%`, display: "flex", flexDirection: "column", justifyContent: "flex-end", cursor: onPick ? "pointer" : "default", minWidth: 3 }}
              >
                {parts.map((part, pi) => (
                  <div key={pi} style={{ background: part.color, height: totals[i] && part.n ? `${(part.n / totals[i]) * 100}%` : 0, borderRadius: 2 }} />
                ))}
              </div>
            </Tooltip>
          );
        })}
      </div>
    </div>
  );
}
