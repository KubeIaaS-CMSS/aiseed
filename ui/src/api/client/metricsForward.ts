import type { MetricsForward, MetricsForwardTest, MetricsForwardUpdate } from "../../metricsForwardApi";
import { getJSON, sendJSON } from "../http";

export const metricsForwardApi = {
  metricsForward: () => getJSON<MetricsForward>("/api/v1/metrics-forward"),
  updateMetricsForward: (body: MetricsForwardUpdate) => sendJSON<MetricsForward>("PUT", "/api/v1/metrics-forward", body),
  testMetricsForward: (body: MetricsForwardUpdate) => sendJSON<MetricsForwardTest>("POST", "/api/v1/metrics-forward/test", body),
};
