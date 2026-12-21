import assert from "node:assert/strict";
import fs from "node:fs";
import { afterEach, test } from "node:test";
import { JSDOM } from "jsdom";
import React from "react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
for (const name of ["window", "document", "navigator", "HTMLElement", "SVGElement", "Element", "Node", "MutationObserver", "ShadowRoot"] as const) Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
const i18n = createInstance();
await i18n.use(initReactI18next).init({ lng: "en", resources: { en: { ai: JSON.parse(fs.readFileSync(new URL("../src/i18n/locales/en/ai.json", import.meta.url), "utf8")) } }, interpolation: { escapeValue: false } });
const { default: userEvent } = await import("@testing-library/user-event");
const { cleanup, fireEvent, render, screen, waitFor } = await import("@testing-library/react");
const { ChangeCard } = await import("../src/assistant/AssistantChanges.tsx");
const { api } = await import("../src/api.ts");
const original = api.aiChangeDecision;
afterEach(() => { cleanup(); api.aiChangeDecision = original; });
const pending = { id: "saved", status: "pending", expires_at: new Date(Date.now() + 60_000).toISOString(), actions: [{ method: "PUT", path: "/api/v1/deployments/1/replicas", pattern: "/api/v1/deployments/{id}/replicas", impact: "reversible", reason: "requested scale", body_json: '{\n  "replicas": 2\n}' }] };
function view(card = pending, onResult = (_: unknown) => {}) { render(<I18nextProvider i18n={i18n}><ChangeCard card={card} onResult={onResult} /></I18nextProvider>); }
test("confirmation displays exact request and disables repeated submission while running", async () => {
 let finish!: (x: typeof pending) => void; let calls = 0;
 api.aiChangeDecision = async () => { calls++; return new Promise((resolve) => { finish = resolve; }); };
 view();
 assert.ok(screen.getByText("/api/v1/deployments/1/replicas")); assert.ok(screen.getByText(/"replicas": 2/));
 const confirm = screen.getByRole("button", { name: "Confirm" });
 fireEvent.click(confirm); fireEvent.click(confirm);
 assert.equal(calls, 1); assert.equal(confirm.hasAttribute("disabled"), true);
 assert.equal(screen.getByRole("button", { name: "Ignore" }).hasAttribute("disabled"), true);
 finish({ ...pending, status: "done" });
 await waitFor(() => assert.ok(screen.getByText("Completed")));
});
test("ignore is keyboard accessible and never calls confirm", async () => {
 let decision = ""; api.aiChangeDecision = async (_id, value) => { decision = value; return { ...pending, status: "ignored" }; };
 const user = userEvent.setup();
 view(); const ignore = screen.getByRole("button", { name: "Ignore" }); ignore.focus(); assert.equal(document.activeElement, ignore); await user.keyboard("{Enter}");
 await waitFor(() => assert.equal(decision, "ignore")); await waitFor(() => assert.ok(screen.getByText("Ignored")));
});
test("expired cards and unknown network outcomes cannot be resubmitted", async () => {
 view({ ...pending, expires_at: "2000-01-01T00:00:00Z" });
 assert.equal(screen.getByRole("button", { name: "Confirm" }).hasAttribute("disabled"), true); assert.ok(screen.getByText("Expired")); cleanup();
 api.aiChangeDecision = async () => { throw new Error("network"); };
 view(); fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
 await waitFor(() => assert.ok(screen.getByText("Result unknown. Check the resource before requesting another action.")));
 assert.equal(screen.getByRole("button", { name: "Confirm" }).hasAttribute("disabled"), true);
});

test("partial failure shows each result and execution cannot be repeated", () => {
 view({...pending, status: "failed", actions: [...pending.actions, ...pending.actions, ...pending.actions], results: [{status: "done", http_status: 200}, {status: "failed", http_status: 409}, {status: "skipped"}]} as typeof pending);
 assert.ok(screen.getByText("Completed 200")); assert.ok(screen.getByText(/Failed; later actions stopped 409/)); assert.ok(screen.getByText("Skipped"));
 assert.equal(screen.queryByRole("button", {name: "Confirm"}), null);
});
test("stopping a confirmation wait leaves an unknown non-replayable result", async () => {
 api.aiChangeDecision = async (_id, _value, signal) => new Promise((_resolve, reject) => signal?.addEventListener("abort", () => reject(new Error("aborted"))));
 const user = userEvent.setup(); view(); screen.getByRole("button", {name: "Confirm"}).focus(); await user.keyboard(" ");
 fireEvent.click(screen.getByRole("button", {name: "Stop waiting"}));
 await waitFor(() => assert.ok(screen.getByText("Result unknown. Check the resource before requesting another action.")));
 assert.equal(screen.getByRole("button", {name: "Confirm"}).hasAttribute("disabled"), true);
});
