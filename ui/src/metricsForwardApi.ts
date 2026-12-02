// Wire types of the VictoriaMetrics metrics forwarder (dto/metric_forward.go):
// GET/PUT /api/v1/metrics-forward and POST /api/v1/metrics-forward/test.
import type { TelemetryHeaderUpdate } from "./telemetryApi";

export interface MetricsForwardStatus {
  active: boolean;
  // The import URL in use, empty when forwarding is off.
  import_url: string;
  // Since the server started: samples VM accepted, lost before sending,
  // refused or undeliverable, and still in the queue.
  forwarded: number;
  dropped: number;
  failed: number;
  queued: number;
  last_error: string;
  last_error_at: number | null;
  last_forward_at: number | null;
  // Why the stored setting could not be applied; "" when it was.
  setting_error: string;
}

export interface MetricsForward {
  enabled: boolean;
  // The address as entered, not the resolved import URL.
  endpoint: string;
  // Stored headers by name; their values never come back.
  headers: { name: string }[];
  status: MetricsForwardStatus;
}

// The whole setting. A header whose value is null keeps its stored value.
export interface MetricsForwardUpdate {
  enabled: boolean;
  endpoint: string;
  headers: TelemetryHeaderUpdate[];
}

export interface MetricsForwardTest {
  ok: boolean;
  import_url: string;
  error: string;
}
