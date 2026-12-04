import { createContext, useContext, useState, type ReactNode } from "react";
import { Notice } from "../ui-kit/Notice";
import { useTranslation } from "react-i18next";
import TimeRangePicker from "./TimeRangePicker";
import { resolveRange, type TimeRangeSelection } from "../timeRange";

const initial: TimeRangeSelection = { kind: "quick", key: "15m" };
type WindowState = [TimeRangeSelection, (next: TimeRangeSelection) => void];
const SharedWindow = createContext<WindowState | null>(null);

export function MetricWindowProvider({ children }: { children: ReactNode }) {
  const state = useState<TimeRangeSelection>(initial);
  return <SharedWindow.Provider value={state}>{children}</SharedWindow.Provider>;
}

export function useMetricWindow(): WindowState {
  const shared = useContext(SharedWindow);
  const local = useState<TimeRangeSelection>(initial);
  return shared ?? local;
}

// The metric window ceiling matches the server's monitorWindowMax (30 days,
// ADR 0085): VictoriaMetrics is the only metrics store, and its retention
// is configured on the VM side (-retentionPeriod), not read from the
// data-retention setting here. The old code polled metrics_hours (default
// 72h) which clipped 1w/1mo selections to a stale SQLite-era limit.
const METRIC_RETENTION_DAYS = 30;
const METRIC_RETENTION_MS = METRIC_RETENTION_DAYS * 24 * 60 * 60 * 1000;

export function useMetricRange(selection: TimeRangeSelection) {
  return {
    ...resolveRange(selection, Date.now(), METRIC_RETENTION_MS),
    retentionDays: METRIC_RETENTION_DAYS,
  };
}

export function RangeHeader({
  selection,
  onChange,
  beyondRetention,
  retentionDays,
  children,
}: {
  selection: TimeRangeSelection;
  onChange: (next: TimeRangeSelection) => void;
  beyondRetention?: boolean;
  retentionDays?: number;
  children?: ReactNode;
}) {
  const { t } = useTranslation("deployments");
  return (
    <div className="mb-3">
      <div className={children ? "deployment-metric-toolbar" : undefined}>
        {children}
        <TimeRangePicker deploymentDetail size="small" value={selection} onChange={(next) => next && onChange(next)}
          className={children ? "contents" : undefined} />
      </div>
      {beyondRetention && (
        <Notice className="mt-2" tone="warning" title={t("timeRange.beyondRetention", { days: retentionDays })} />
      )}
    </div>
  );
}
