import { createI18n } from "./helpers/dom.ts";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import type { DeclaredRoute } from "../src/inferenceApi.ts";
const { render, screen, fireEvent, waitFor, cleanup } = await import("@testing-library/react");
const { default: DeclaredRoutes } = await import("../src/components/DeclaredRoutes.tsx");
const { i18n } = await createI18n(["inferenceTemplates"]);
afterEach(cleanup);

const route: DeclaredRoute = {
  name: "predict", path: "/predict", methods: ["POST"],
  example: { request: { method: "POST", endpoint: "/serve/model/predict", content_type: "application/json", body: {} }, curl: "server cURL example", python: "server Python example" },
};
function view(routes?: DeclaredRoute[]) {
  return render(<I18nextProvider i18n={i18n}><DeclaredRoutes routes={routes} /></I18nextProvider>);
}
test("empty declarations render no usage section", () => {
  const result = view([]);
  assert.equal(result.container.textContent, "");
});
test("route details copy the server example without rebuilding a request", async () => {
  let copied = "";
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: async (value: string) => { copied = value; } } });
  const result = view([route]);
  const summary = screen.getByText("POST /predict");
  const details = summary.closest("details")!;
  assert.equal(details.open, false);
  fireEvent.click(summary);
  assert.equal(details.open, true);
  fireEvent.click(screen.getByRole("button", { name: "Copy cURL example" }));
  await waitFor(() => assert.equal(copied, route.example!.curl));
  fireEvent.click(screen.getByRole("button", { name: "Copy Python example" }));
  await waitFor(() => assert.equal(copied, route.example!.python));
  result.rerender(<I18nextProvider i18n={i18n}><DeclaredRoutes routes={[{ ...route, example: undefined }]} /></I18nextProvider>);
  assert.ok(screen.getByText("POST /predict"));
  assert.equal(screen.queryByRole("button"), null);
});
