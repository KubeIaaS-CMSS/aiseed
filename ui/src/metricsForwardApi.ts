// Wire types of the metrics storage setting (dto/metric_forward.go):
// GET/PUT /api/v1/metrics-forward and POST /api/v1/metrics-forward/test.
// VictoriaMetrics is the only metrics store (ADR 0085). The mode selects
// either the bundled child process or one external endpoint.
import type { TelemetryHeaderUpdate } from "./telemetryApi";

export type StorageMode = "local" | "external" | "config";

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
  // "local" and "external" are saved settings; "config" is inherited from
  // server.yaml and cannot be used as a save target.
  mode: StorageMode;
  // The external base address; config mode inherits it from server.yaml.
  // Local mode does not expose the bundled child's loopback URL.
  endpoint: string;
  // Stored headers by name; their values never come back.
  headers: { name: string }[];
  status: MetricsForwardStatus;
}

// The whole setting. A header whose value is null keeps its stored value.
export interface MetricsForwardUpdate {
  mode?: StorageMode;
  endpoint: string;
  headers: TelemetryHeaderUpdate[];
}

export interface MetricsForwardTest {
  ok: boolean;
  import_url: string;
  error: string;
}
