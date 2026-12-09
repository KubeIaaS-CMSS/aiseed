// Wire types of the log storage setting (dto/logs_storage.go):
// GET/PUT /api/v1/logs-storage and POST /api/v1/logs-storage/test.
// VictoriaLogs is the only log store (ADR 0086). The mode selects either
// the bundled child process or one external endpoint.
import type { TelemetryHeaderUpdate } from "./telemetryApi";

export type StorageMode = "local" | "external" | "config";

export interface LogsStorageStatus {
  // The insert URL batches are posted to, empty when no endpoint is set.
  insert_url: string;
  // Since the server started: lines VictoriaLogs accepted directly
  // (appended), parked on disk for replay (spooled), delivered later
  // (replayed), lost to a full spool (spool_dropped) or lost outright
  // (dropped).
  appended: number;
  spooled: number;
  replayed: number;
  spool_dropped: number;
  dropped: number;
  // Undelivered backlog on disk.
  spool_bytes: number;
  spool_files: number;
  // Unwritten data is waiting in the spool: VL is behind or unreachable.
  degraded: boolean;
  // Why the stored setting could not be applied; "" when it was.
  setting_error: string;
}

export interface LogsStorage {
  // "local" and "external" are saved settings; "config" is inherited from
  // server.yaml and cannot be used as a save target.
  mode: StorageMode;
  // The external base address; config mode inherits it from server.yaml.
  // Local mode does not expose the bundled child's loopback URL.
  endpoint: string;
  // Stored headers by name; their values never come back.
  headers: { name: string }[];
  status: LogsStorageStatus;
}

// The whole setting. A header whose value is null keeps its stored value.
export interface LogsStorageUpdate {
  mode?: StorageMode;
  endpoint: string;
  headers: TelemetryHeaderUpdate[];
}

export interface LogsStorageTest {
  ok: boolean;
  insert_url: string;
  error: string;
}
