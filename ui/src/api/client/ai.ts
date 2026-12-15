import { readSSE } from "../../sse";
import { getJSON, localizedResponseError, sendJSON, type List } from "../http";
import type { AIAnswer, AIAskRequest, AIAvailability, AIConfig, AIConfigDeleteResult, AIConfigInput, AIConfigModels, AIConfigModelsResult, AIConfigPatch, AIConfigTest, AIConfigTestResult, AIFinding, AIModelFit, AIPlatformModel, AIPresetDictionary, AIStreamEvent } from "../ai";

export const aiApi = {
  /**
   * aiAvailable asks whether the assistant can answer with what is picked: a
   * stored service (configID), a model this platform serves (model), or the
   * default service when neither is named.
   */
  aiAvailable: (configID?: number, model?: string) => {
    const query = new URLSearchParams();
    if (configID) query.set("config_id", String(configID));
    if (model) query.set("model", model);
    const suffix = query.toString();
    return getJSON<AIAvailability>(suffix ? `/api/v1/ai/available?${suffix}` : "/api/v1/ai/available");
  },
  /**
   * aiPlatformModels lists the models this platform serves that can answer a
   * chat (GET /api/v1/playground/models). The assistant names one of them and
   * the server calls the platform's own entry: nothing is configured, and no
   * address is stored anywhere.
   */
  aiPlatformModels: async () => {
    const catalog = await getJSON<{ models?: { id?: string; operations?: { type?: string }[] }[] }>("/api/v1/playground/models");
    return (catalog.models ?? [])
      .filter((model) => !!model.id && (model.operations ?? []).some((operation) => operation.type === "openai.chat"))
      .map((model) => ({ id: model.id as string }) satisfies AIPlatformModel);
  },
  aiConfigs: () =>
    getJSON<List<AIConfig>>("/api/v1/ai/configs"),
  aiPresets: () =>
    getJSON<AIPresetDictionary>("/api/v1/ai/presets"),
  createAIConfig: (body: AIConfigInput) =>
    sendJSON<AIConfig>("POST", "/api/v1/ai/configs", body),
  updateAIConfig: (id: number, body: AIConfigPatch) =>
    sendJSON<AIConfig>("PATCH", `/api/v1/ai/configs/${id}`, body),
  testAIConfig: (body: AIConfigTest) =>
    sendJSON<AIConfigTestResult>("POST", "/api/v1/ai/configs/test", body),
  aiConfigModels: (body: AIConfigModels) =>
    sendJSON<AIConfigModelsResult>("POST", "/api/v1/ai/configs/models", body),
  deleteAIConfig: (id: number) =>
    sendJSON<AIConfigDeleteResult>("DELETE", `/api/v1/ai/configs/${id}`),
  aiAsk: (body: AIAskRequest, signal?: AbortSignal) =>
    sendJSON<AIAnswer>("POST", "/api/v1/ai/ask", body, signal),
  /**
   * aiAskStream asks with the answer streamed: onEvent sees each tool call,
   * text and reasoning delta, then one done or error event. A failure before
   * the model is asked (no endpoint, unknown subject) rejects like aiAsk.
   */
  aiAskStream: async (body: AIAskRequest, onEvent: (event: AIStreamEvent) => void, signal?: AbortSignal) => {
    const path = "/api/v1/ai/ask";
    const res = await fetch(path, {
      method: "POST",
      credentials: "include",
      headers: { "Content-Type": "application/json", Accept: "text/event-stream" },
      body: JSON.stringify(body),
      signal,
    });
    if (!res.ok) throw await localizedResponseError(res, `${path}: ${res.status}`);
    if (!res.body) throw new Error(`${path}: no response body`);
    await readSSE(res.body, (type, data) => {
      if (!["step", "text", "reasoning", "done", "error"].includes(type)) return;
      onEvent({ type, ...JSON.parse(data) } as AIStreamEvent);
    });
  },
  aiInstanceFindings: (uuid: string, signal?: AbortSignal) =>
    getJSON<List<AIFinding>>(`/api/v1/ai/instances/${encodeURIComponent(uuid)}/findings`, signal),
  aiModelFit: (id: number, signal?: AbortSignal) =>
    getJSON<AIModelFit>(`/api/v1/ai/models/${id}/fit`, signal),
};
