import type { TelemetryExport, TelemetryExportTest, TelemetryExportUpdate } from "../../telemetryApi";
import { platformRequest } from "./platform";

export const telemetryApi = {
  telemetryExport: (reason: string) => platformRequest<TelemetryExport>("telemetry.export.read", 0, reason, "GET", "/api/v1/telemetry/export"),
  updateTelemetryExport: (body: TelemetryExportUpdate, reason: string) => platformRequest<TelemetryExport>("telemetry.export.write", 0, reason, "PUT", "/api/v1/telemetry/export", body),
  testTelemetryExport: (body: TelemetryExportUpdate, reason: string) => platformRequest<TelemetryExportTest>("telemetry.export.write", 0, reason, "POST", "/api/v1/telemetry/export/test", body),
};
