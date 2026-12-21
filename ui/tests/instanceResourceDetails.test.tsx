import { createI18n, dom } from "./helpers/dom.ts";
import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import type { Instance } from "../src/api.ts";

const { cleanup, render, screen, waitFor, act } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { default: LaunchDetails } = await import("../src/pages/InstanceLaunchDetails.tsx");
const originalFetch = globalThis.fetch;
afterEach(() => { cleanup(); globalThis.fetch = originalFetch; });
after(() => dom.window.close());
const instance = (uuid: string) => ({ uuid, state: "running" }) as Instance;
const next = { cpu_millis: 1500, memory_bytes: 268435456, cpu_source: "deployment", memory_source: "deployment" };
const response = (body: unknown, status = 200) => new Response(JSON.stringify(body), {
  status, headers: { "Content-Type": "application/json" },
});

test("the actual launch panel reads selected instance detail and shows pending server limits in en/zh", async () => {
  for (const locale of ["en", "zh"] as const) {
    const calls: string[] = [];
    globalThis.fetch = (async (input) => {
      calls.push(String(input));
      assert.equal(String(input), "/api/v1/instances/selected");
      return response({ uuid: "selected", next_resources: next });
    }) as typeof fetch;
    const { i18n } = await createI18n(["deploy", "deployments"], locale);
    render(<I18nextProvider i18n={i18n}><LaunchDetails inst={instance("selected")} preparation="" /></I18nextProvider>);
    assert.ok(await screen.findByText(locale === "en" ? "Limits on next start" : "下次启动上限"));
    assert.ok(screen.getByText(locale === "en" ? "CPU: 1.5 cores · Memory: 0.25 GiB" : "CPU：1.5 核 · 内存：0.25 GiB"));
    assert.deepEqual(calls, ["/api/v1/instances/selected"]);
    cleanup();
  }
});

test("a failed selected-detail read keeps current snapshot, shows failure, and retry recovers", async () => {
  let attempts = 0;
  globalThis.fetch = (async () => ++attempts === 1 ? response({ error: "unavailable" }, 503)
    : response({ uuid: "selected", resources: next, next_unlimited: true })) as typeof fetch;
  const { i18n } = await createI18n(["deploy", "deployments"], "en");
  render(<I18nextProvider i18n={i18n}><LaunchDetails inst={{ ...instance("selected"), resources: next }} preparation="" /></I18nextProvider>);
  assert.ok(await screen.findByRole("alert"));
  assert.ok(screen.getByText(/CPU: 1.5.*0.25 GiB/));
  assert.equal(Boolean(screen.queryByText("Limits on next start")), false);
  await userEvent.setup().click(screen.getByRole("button", { name: "Retry limits" }));
  assert.ok(await screen.findByText("Limits on next start"));
  assert.equal(Boolean(screen.queryByRole("alert")), false);
  assert.equal(attempts, 2);
});

test("switching selected instances hides late detail from the previous instance", async () => {
  let finishFirst: (value: Response) => void = () => { throw new Error("first read not started"); };
  globalThis.fetch = (async (input) => String(input).endsWith("/first")
    ? new Promise<Response>(resolve => { finishFirst = resolve; })
    : response({ uuid: "second" })) as typeof fetch;
  const { i18n } = await createI18n(["deploy", "deployments"], "en");
  const tree = (uuid: string) => <I18nextProvider i18n={i18n}><LaunchDetails inst={instance(uuid)} preparation="" /></I18nextProvider>;
  const view = render(tree("first"));
  view.rerender(tree("second"));
  await waitFor(() => assert.equal(Boolean(screen.queryByRole("status")), false));
  await act(async () => { finishFirst(response({ uuid: "first", next_resources: next })); });
  assert.equal(Boolean(screen.queryByText("Limits on next start")), false);
  assert.equal(Boolean(screen.queryByText(/0.25 GiB/)), false);
});
