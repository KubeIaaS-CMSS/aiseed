// Wire types of the log storage setting (dto/logs_storage.go):
// GET/PUT /api/v1/logs-storage and POST /api/v1/logs-storage/test.
// VictoriaLogs is the only log store (ADR 0086), so the setting is the
// endpoint and auth headers — there is no enabled switch.
import type { TelemetryHeaderUpdate } from "./telemetryApi";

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
  // The address as entered, not the resolved insert URL.
  endpoint: string;
  // Stored headers by name; their values never come back.
  headers: { name: string }[];
  status: LogsStorageStatus;
}

// The whole setting. A header whose value is null keeps its stored value.
export interface LogsStorageUpdate {
  endpoint: string;
  headers: TelemetryHeaderUpdate[];
}

export interface LogsStorageTest {
  ok: boolean;
  insert_url: string;
  error: string;
}
