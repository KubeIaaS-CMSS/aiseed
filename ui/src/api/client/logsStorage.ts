import type { LogsStorage, LogsStorageTest, LogsStorageUpdate } from "../../logsStorageApi";
import { getJSON, sendJSON } from "../http";

export const logsStorageApi = {
  logsStorage: () => getJSON<LogsStorage>("/api/v1/logs-storage"),
  updateLogsStorage: (body: LogsStorageUpdate) => sendJSON<LogsStorage>("PUT", "/api/v1/logs-storage", body),
  testLogsStorage: (body: LogsStorageUpdate) => sendJSON<LogsStorageTest>("POST", "/api/v1/logs-storage/test", body),
};
