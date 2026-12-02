import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

const closeChannels = trackMessageChannels();
const { i18n, locale } = await createI18n(["settings", "common"]);
const { cleanup, render, screen, waitFor } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const apiModule = await import("../src/api.ts");
const { APIError } = await import("../src/apiError.ts");
const { default: MetricsForwardCard } = await import("../src/pages/settings/MetricsForwardCard.tsx");
// The card reports saves through the platform toast channel, which renders
// into the Toaster the app's feedback host mounts.
const { Toaster } = await import("../src/components/ui/toast.tsx");
type MetricsForward = import("../src/metricsForwardApi.ts").MetricsForward;
type MetricsForwardUpdate = import("../src/metricsForwardApi.ts").MetricsForwardUpdate;

const tl = locale.settings.metricsForward as Record<string, string> & { state: Record<string, string> };
const original = {
  metricsForward: apiModule.api.metricsForward,
  updateMetricsForward: apiModule.api.updateMetricsForward,
  me: apiModule.api.me,
};

const idle = {
  active: false, import_url: "", forwarded: 0, dropped: 0, failed: 0, queued: 0,
  last_error: "", last_error_at: null, last_forward_at: null, setting_error: "",
};

function forwarded(over: Partial<MetricsForward> = {}): MetricsForward {
  return { enabled: false, endpoint: "", headers: [], status: idle, ...over };
}

function stub({ role = "admin", load }: { role?: string; load: () => Promise<MetricsForward> }) {
  const updates: MetricsForwardUpdate[] = [];
  let saveError: Error | null = null;
  let loads = 0;
  apiModule.api.me = (async () => ({ id: 1, username: role, role })) as typeof apiModule.api.me;
  apiModule.api.metricsForward = async () => {
    loads++;
    return load();
  };
  apiModule.api.updateMetricsForward = async (body) => {
    updates.push(body);
    if (saveError) throw saveError;
    return forwarded({
      enabled: body.enabled,
      endpoint: body.endpoint,
      headers: body.headers.map((header) => ({ name: header.name })),
      status: { ...idle, active: body.enabled, import_url: body.enabled ? `${body.endpoint}/api/v1/import` : "" },
    });
  };
  return {
    updates,
    loads: () => loads,
    failSaveWith: (error: Error) => { saveError = error; },
  };
}

function renderCard() {
  const user = userEvent.setup();
  render(<><Toaster /><I18nextProvider i18n={i18n}><MetricsForwardCard /></I18nextProvider></>);
  return user;
}

const saveButton = () => screen.getByRole("button", { name: locale.settings.common.save });
const endpoint = () => screen.getByRole("textbox", { name: tl.endpoint }) as HTMLInputElement;

afterEach(() => {
  cleanup();
  Object.assign(apiModule.api, original);
});
after(() => closeChannels());

test("filling the URL and saving enables forwarding, keeping stored header secrets", async () => {
  const requests = stub({ load: async () => forwarded({ headers: [{ name: "Authorization" }] }) });
  const user = renderCard();
  await waitFor(() => assert.equal(endpoint().disabled, false));
  assert.ok(screen.getByText(tl.state.off));
  await user.type(endpoint(), "http://127.0.0.1:8428");
  assert.equal(requests.updates.length, 0, "typing alone does not save");
  await user.click(saveButton());
  await waitFor(() => assert.equal(requests.updates.length, 1));
  assert.deepEqual(requests.updates[0], {
    enabled: true,
    endpoint: "http://127.0.0.1:8428",
    headers: [{ name: "Authorization", value: null }],
  });
  assert.ok(await screen.findByText(tl.saved));
  assert.ok(await screen.findByText(tl.state.on));
  assert.ok(screen.getByText(/127\.0\.0\.1:8428\/api\/v1\/import/));
});

test("an active forwarder can be stopped without losing the stored address", async () => {
  const requests = stub({
    load: async () => forwarded({
      enabled: true, endpoint: "http://vm:8428", headers: [{ name: "Authorization" }],
      status: { ...idle, active: true, import_url: "http://vm:8428/api/v1/import" },
    }),
  });
  const user = renderCard();
  await waitFor(() => assert.equal(endpoint().value, "http://vm:8428"));
  await user.click(screen.getByRole("button", { name: tl.stop }));
  await waitFor(() => assert.equal(requests.updates.length, 1));
  assert.deepEqual(requests.updates[0], { enabled: false, endpoint: "http://vm:8428", headers: [{ name: "Authorization", value: null }] });
  assert.ok(await screen.findByText(tl.stopped));
  assert.ok(await screen.findByText(tl.state.off));
});

test("a refused URL names the server's reason", async () => {
  const requests = stub({ load: async () => forwarded() });
  requests.failSaveWith(new APIError("METRICS_FORWARD_ENDPOINT_INVALID", undefined, "endpoint must be an http(s) URL", 400));
  const user = renderCard();
  await waitFor(() => assert.equal(endpoint().disabled, false));
  await user.type(endpoint(), "vm:8428");
  await user.click(saveButton());
  assert.ok(await screen.findByText(locale.common.apiError.METRICS_FORWARD_ENDPOINT_INVALID));
});

test("the status shows the counters, a late error and an unusable stored setting", async () => {
  const at = Date.UTC(2026, 11, 2, 8, 0, 0);
  stub({ load: async () => forwarded({
    enabled: true, endpoint: "http://vm:8428",
    status: { ...idle, active: true, import_url: "http://vm:8428/api/v1/import", forwarded: 120, dropped: 3, failed: 7, queued: 2,
      last_error: "vm answered 503: busy", last_error_at: at + 1000, last_forward_at: at },
  }) });
  renderCard();
  const counts = tl.counts
    .replace("{{forwarded}}", "120")
    .replace("{{dropped}}", "3")
    .replace("{{failed}}", "7")
    .replace("{{queued}}", "2");
  assert.ok(await screen.findByText(counts));
  assert.ok(screen.getByText(/vm answered 503: busy/));
  assert.ok(screen.getByText(tl.state.failing), "an error after the last success reads as failing");
  cleanup();

  stub({ load: async () => forwarded({ status: { ...idle, setting_error: "metrics_forward header \"A\": decrypt failed" } }) });
  renderCard();
  assert.ok(await screen.findByText(tl.settingError));
  assert.ok(screen.getByText(tl.state.broken));
});

test("a failed load is reported and can be retried; a viewer cannot save", async () => {
  let fail = true;
  const requests = stub({ load: async () => {
    if (fail) throw new Error("settings offline");
    return forwarded({ endpoint: "http://vm:8428" });
  } });
  const user = renderCard();
  assert.ok(await screen.findByText(/settings offline/));
  assert.equal((saveButton() as HTMLButtonElement).disabled, true);
  fail = false;
  await user.click(screen.getByRole("button", { name: locale.common.actions.retry }));
  await waitFor(() => assert.equal(endpoint().value, "http://vm:8428"));
  assert.equal(requests.loads(), 2);
  cleanup();

  stub({ role: "user", load: async () => forwarded({ endpoint: "http://vm:8428" }) });
  renderCard();
  assert.ok(await screen.findByText(tl.adminOnly));
  await waitFor(() => assert.equal(endpoint().value, "http://vm:8428"));
  assert.equal(endpoint().disabled, true);
  assert.equal((saveButton() as HTMLButtonElement).disabled, true);
});
