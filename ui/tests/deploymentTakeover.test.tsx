import assert from "node:assert/strict";
import { listPage, list } from "./helpers/listPage.ts";
import fs from "node:fs";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { JSDOM } from "jsdom";
import React from "react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { openSelect } from "./helpers/zeronSelect.ts";

// ADR 0094: taking over a served name moves the public model name (and the
// keys scoped to it) onto the target deployment. The list offers the entry
// on a running deployment; the dialog offers only the deployments that still
// hold a name; the server re-checks every rule and answers a localized code.

const closeChannels = trackMessageChannels();
const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
for (const name of ["window", "document", "navigator", "HTMLElement", "HTMLBodyElement", "HTMLHtmlElement", "HTMLInputElement", "HTMLButtonElement", "SVGElement", "Element", "Node", "MutationObserver", "ShadowRoot", "File", "Blob"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });
Object.defineProperty(globalThis, "getComputedStyle", { value: (element: Element) => dom.window.getComputedStyle(element), configurable: true });
Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }) });
class ResizeObserverStub { observe() {} unobserve() {} disconnect() {} }
Object.defineProperty(globalThis, "ResizeObserver", { value: ResizeObserverStub, configurable: true });
Object.defineProperties(dom.window.HTMLElement.prototype, {
  attachEvent: { configurable: true, value() {} },
  detachEvent: { configurable: true, value() {} },
});
class Events { addEventListener() {} removeEventListener() {} close() {} }
Object.defineProperty(globalThis, "EventSource", { value: Events, configurable: true });

const i18n = createInstance();
await i18n.use(initReactI18next).init({
  lng: "en",
  fallbackLng: "en",
  resources: { en: {
    deployments: JSON.parse(fs.readFileSync(new URL("../src/i18n/locales/en/deployments.json", import.meta.url), "utf8")),
    common: JSON.parse(fs.readFileSync(new URL("../src/i18n/locales/en/common.json", import.meta.url), "utf8")),
  } },
  defaultNS: "deployments",
  interpolation: { escapeValue: false },
});

const { MemoryRouter } = await import("react-router-dom");
const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { api } = await import("../src/api.ts");
const { APIError } = await import("../src/apiError.ts");
const { default: DeploymentsPage } = await import("../src/pages/DeploymentsPage.tsx");

const originals = { deploymentsPage: api.deploymentsPage, deployments: api.deployments, nodes: api.nodes, routingPolicies: api.routingPolicies, takeoverServedName: api.takeoverServedName };
afterEach(() => { cleanup(); Object.assign(api, originals); });
after(() => { closeChannels(); dom.window.close(); });

const row = (over: Record<string, unknown>) => ({
  id: 1, name: "deployment", model_name: "model", model_id: 1, served_name: "public-name",
  engine: "vllm", node_uuid: "node", desired_state: "active", runtime_state: "running",
  sleepable: false, health: { status: "off", threshold_sec: 60, last: null, recent_mean_ms: null, recent_ok: 0, recent: [] },
  replicas: 1, ready_replicas: 1, template_deviated: false, created_at: "2026-09-05T00:00:00Z", operations: [],
  ...over,
});

function renderPage(rows: ReturnType<typeof row>[], candidates: ReturnType<typeof row>[]) {
  api.deploymentsPage = async () => listPage(rows);
  api.deployments = async () => list(candidates);
  api.nodes = async () => { throw new Error("the list page fetched every node without an open detail"); };
  api.routingPolicies = async () => list([]);
  render(<I18nextProvider i18n={i18n}><MemoryRouter initialEntries={["/deployments"]}><DeploymentsPage /></MemoryRouter></I18nextProvider>);
}

async function openTakeover(name: string) {
  const cell = await screen.findByRole("cell", { name });
  const user = userEvent.setup();
  await user.click(within(cell.closest("tr")!).getByRole("button", { name: "More Actions" }));
  // The antd icon prepends its own aria-label to the item's accessible name.
  await user.click(await screen.findByRole("menuitem", { name: /Take Over Served Name/ }));
  return screen.findByRole("dialog", { name: `Take Over a Served Name — ${name}` });
}

test("the dialog offers only deployments that still hold a served name, then posts the choice and refetches", async () => {
  const target = row({ id: 1, name: "replacement", served_name: "" });
  const source = row({ id: 2, name: "old-service", served_name: "public-model" });
  const nameless = row({ id: 3, name: "nameless", served_name: "" });
  const retiring = row({ id: 4, name: "retiring", served_name: "going-away", desired_state: "deleting" });
  renderPage([target, source], [target, source, nameless, retiring]);
  const calls: Array<[number, number]> = [];
  api.takeoverServedName = async (id: number, from: number) => { calls.push([id, from]); return row({ id, name: "replacement", served_name: "public-model" }) as never; };
  let pages = 0;
  const paged = api.deploymentsPage;
  api.deploymentsPage = async (query) => { pages += 1; return paged(query); };

  const dialog = await openTakeover("replacement");
  const confirm = within(dialog).getByRole("button", { name: "Take Over" });
  assert.ok((confirm as HTMLButtonElement).disabled, "nothing is picked yet");

  const trigger = within(dialog).getByRole("combobox", { name: "Deployment to take the name from" });
  const offered = await openSelect(trigger);
  assert.deepEqual(offered, ["old-service (public-model)"], "self, nameless and deleting deployments are not sources");
  // The only offer is highlighted on open; Enter takes it.
  await userEvent.setup().keyboard("{Enter}");
  await waitFor(() => assert.equal(trigger.getAttribute("aria-expanded"), "false"));
  await waitFor(() => assert.ok(!(confirm as HTMLButtonElement).disabled));

  const before = pages;
  await userEvent.setup().click(confirm);
  await waitFor(() => assert.deepEqual(calls, [[1, 2]]));
  await screen.findByText("Took over the served name public-model");
  await waitFor(() => assert.equal(screen.queryByRole("dialog", { name: /Take Over a Served Name/ }), null));
  await waitFor(() => assert.ok(pages > before, "the list refetches after the takeover"));
});

test("a refused takeover shows the server's reason and keeps the dialog open", async () => {
  const target = row({ id: 1, name: "replacement", served_name: "" });
  const source = row({ id: 2, name: "old-service", served_name: "public-model" });
  renderPage([target, source], [target, source]);
  api.takeoverServedName = async () => { throw new APIError("TAKEOVER_TARGET_NOT_READY", { state: "stopped" }, "target is not ready", 409); };

  const dialog = await openTakeover("replacement");
  const trigger = within(dialog).getByRole("combobox", { name: "Deployment to take the name from" });
  await openSelect(trigger);
  await userEvent.setup().keyboard("{Enter}");
  await userEvent.setup().click(within(dialog).getByRole("button", { name: "Take Over" }));
  await screen.findByText(/Only an active deployment with a ready replica can take over a served name/);
  assert.ok(screen.queryByRole("dialog", { name: "Take Over a Served Name — replacement" }), "the dialog stays open so the operator can retry or cancel");
});

test("a running deployment without a served name cannot open the playground or copy curl", async () => {
  const namelessRow = row({
    served_name: "",
    operations: [{ type: "openai.chat", renderer: "chat", endpoint: "/v1/chat/completions" }],
  });
  renderPage([namelessRow], []);
  const playground = await screen.findByRole("button", { name: "Open Playground" });
  assert.ok((playground as HTMLButtonElement).disabled, "the gateway routes by served name: nameless answers nothing");
  assert.ok((screen.getByRole("button", { name: "Copy curl" }) as HTMLButtonElement).disabled);
});

test("a stopped deployment cannot take over a served name", async () => {
  const stoppedRow = row({ id: 5, name: "stopped-one", served_name: "", desired_state: "stopped", runtime_state: "stopped" });
  renderPage([stoppedRow], []);
  const cell = await screen.findByRole("cell", { name: "stopped-one" });
  const user = userEvent.setup();
  await user.click(within(cell.closest("tr")!).getByRole("button", { name: "More Actions" }));
  const item = await screen.findByRole("menuitem", { name: /Take Over Served Name/ });
  assert.equal(item.getAttribute("aria-disabled"), "true");
});
