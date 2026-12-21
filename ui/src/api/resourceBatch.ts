import type { ProductMessage } from "../apiError";

export interface BatchCapabilities {
  max_items: number;
  actions: string[];
  restart_strategies?: string[];
  default_restart_strategy?: string;
}
export interface BatchFilter {
  q?: string;
  source?: string;
  operation?: string;
  presence?: string;
  source_id?: string;
  state?: string;
  node?: string;
}
export interface BatchRequest {
  ids?: number[];
  filter?: BatchFilter;
  strategy?: string;
}
export interface BatchItem {
  id: number;
  name?: string;
  status: "eligible" | "ineligible" | "succeeded" | "failed" | "not_executed";
  error?: ProductMessage;
}
export interface BatchResult { items: BatchItem[] }
export interface BatchPreview extends BatchCapabilities, BatchResult {}
