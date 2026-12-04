// Wire types of the metrics storage setting (dto/metric_forward.go):
// GET/PUT /api/v1/metrics-forward and POST /api/v1/metrics-forward/test.
// VictoriaMetrics is the only metrics store (ADR 0085), so the setting is
// the endpoint and auth headers — there is no enabled switch.
import type { TelemetryHeaderUpdate } from "./telemetryApi";

export interface MetricsForwardStatus {
  // The import URL batches are posted to, empty when no endpoint is set.
  import_url: string;
  // Since the server started: samples VM accepted directly (forwarded),
  // parked on disk for replay (spooled), delivered later (replayed), lost
  // to a full spool (spool_dropped) or lost outright (dropped).
  forwarded: number;
  spooled: number;
  replayed: number;
  spool_dropped: number;
  dropped: number;
  // Unwritten data is waiting in the spool: VM is behind or unreachable.
  degraded: boolean;
  // Why the stored setting could not be applied; "" when it was.
  setting_error: string;
}

export interface MetricsForward {
  // The address as entered, not the resolved import URL.
  endpoint: string;
  // Stored headers by name; their values never come back.
  headers: { name: string }[];
  status: MetricsForwardStatus;
}

// The whole setting. A header whose value is null keeps its stored value.
export interface MetricsForwardUpdate {
  endpoint: string;
  headers: TelemetryHeaderUpdate[];
}

export interface MetricsForwardTest {
  ok: boolean;
  import_url: string;
  error: string;
}
