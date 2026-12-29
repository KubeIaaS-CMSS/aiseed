import type { DebugSessionStart, DebugSessionState, DiagnosticsBundle, DiagnosticsBundleStart, DiagnosticsBundles } from "../../diagnosticsApi";
import { platformBlobRequest, platformRequest } from "./platform";

export const diagnosticsApi = {
  debugSession: (reason: string) => platformRequest<DebugSessionState>("diagnostics.read", 0, reason, "GET", "/api/v1/diagnostics/debug-session"),
  startDebugSession: (body: DebugSessionStart, reason: string) => platformRequest<DebugSessionState>("diagnostics.write", 0, reason, "POST", "/api/v1/diagnostics/debug-session", body),
  stopDebugSession: (reason: string) => platformRequest<DebugSessionState>("diagnostics.write", 0, reason, "DELETE", "/api/v1/diagnostics/debug-session"),
  diagnosticsBundles: (reason: string) => platformRequest<DiagnosticsBundles>("diagnostics.read", 0, reason, "GET", "/api/v1/diagnostics/bundles"),
  startDiagnosticsBundle: (body: DiagnosticsBundleStart, reason: string) => platformRequest<DiagnosticsBundle>("diagnostics.write", 0, reason, "POST", "/api/v1/diagnostics/bundles", body),
  downloadDiagnosticsBundle: (id: string, reason: string) => platformBlobRequest("diagnostics.read", 0, reason, "GET", `/api/v1/diagnostics/bundles/${encodeURIComponent(id)}/download`),
};
