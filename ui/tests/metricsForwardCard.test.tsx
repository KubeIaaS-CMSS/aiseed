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
  import_url: "", forwarded: 0, spooled: 0, replayed: 0, spool_dropped: 0, dropped: 0,
  degraded: false, setting_error: "",
};

function stored(over: Partial<MetricsForward> = {}): MetricsForward {
  return { mode: "external", endpoint: "", headers: [], status: idle, ...over };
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
    return stored({
      mode: body.mode ?? "external",
      endpoint: body.endpoint,
      headers: body.headers.map((header) => ({ name: header.name })),
      status: { ...idle, import_url: body.endpoint ? `${body.endpoint}/api/v1/import` : "" },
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
const modeButton = (mode: "local" | "external") =>
  screen.getByRole("tab", { name: (tl.mode as unknown as Record<string, string>)[mode] });

afterEach(() => {
  cleanup();
  Object.assign(apiModule.api, original);
});
after(() => closeChannels());

test("saving an external address retargets the metrics store, keeping stored header secrets", async () => {
  const requests = stub({ load: async () => stored({ headers: [{ name: "Authorization" }] }) });
  const user = renderCard();
  await waitFor(() => assert.equal(endpoint().disabled, false));
  await user.type(endpoint(), "http://127.0.0.1:8428");
  assert.equal(requests.updates.length, 0, "typing alone does not save");
  await user.click(saveButton());
  await waitFor(() => assert.equal(requests.updates.length, 1));
  assert.deepEqual(requests.updates[0], {
    mode: "external",
    endpoint: "http://127.0.0.1:8428",
    headers: [{ name: "Authorization", value: null }],
  });
  assert.ok(await screen.findByText(tl.saved));
  assert.ok(await screen.findByText(tl.state.healthy));
  assert.ok(screen.getByText(/127\.0\.0\.1:8428\/api\/v1\/import/));
});

test("built-in mode switches without exposing or editing a loopback endpoint", async () => {
  const requests = stub({ load: async () => stored({
    mode: "external",
    endpoint: "http://old-vm:8428",
    status: { ...idle, import_url: "http://old-vm:8428/api/v1/import" },
  }) });
  const user = renderCard();
  await waitFor(() => assert.equal(endpoint().disabled, false));
  await user.click(modeButton("local"));
  assert.ok(screen.getByText(tl.switchNotice));
  assert.equal(screen.queryByRole("textbox", { name: tl.endpoint }), null);
  assert.equal(screen.queryByText(/127\.0\.0\.1/), null);
  await user.click(saveButton());
  await waitFor(() => assert.equal(requests.updates.length, 1));
  assert.equal(requests.updates[0].mode, "local");
  assert.equal(requests.updates[0].endpoint, "http://old-vm:8428");
});

test("drafting an external switch from local mode does not expose the local status URL", async () => {
  stub({ load: async () => stored({
    mode: "local",
    endpoint: "http://old-vm:8428",
    status: { ...idle, import_url: "http://127.0.0.1:19428/api/v1/import" },
  }) });
  const user = renderCard();
  await waitFor(() => assert.ok(screen.getByText(tl.modeStatus.replace("{{mode}}", tl.mode.local))));
  await user.click(modeButton("external"));
  assert.ok(screen.getByText(tl.modeStatus.replace("{{mode}}", tl.mode.external)));
  assert.equal(screen.queryByText(/127\.0\.0\.1/), null);
});

test("server.yaml is shown as the inherited source and can be taken over", async () => {
  const requests = stub({ load: async () => stored({
    mode: "config",
    endpoint: "http://config-vm:8428",
    status: { ...idle, import_url: "http://config-vm:8428/api/v1/import" },
  }) });
  const user = renderCard();
  assert.ok(await screen.findByText(tl.configSource));
  assert.ok(screen.getByText(tl.configEndpoint.replace("{{url}}", "http://config-vm:8428")));
  assert.ok(screen.getByText(tl.configTakeover));
  assert.equal(screen.queryByRole("tab", { name: "server.yaml" }), null);
  assert.equal(endpoint().value, "http://config-vm:8428");
  assert.equal(endpoint().disabled, false);
  assert.equal((saveButton() as HTMLButtonElement).disabled, false);
  assert.ok(screen.getByText(tl.switchNotice));
  await user.click(saveButton());
  await waitFor(() => assert.equal(requests.updates.length, 1));
  assert.deepEqual(requests.updates[0], {
    mode: "external",
    endpoint: "http://config-vm:8428",
    headers: [],
  });
});

test("a refused URL names the server's reason", async () => {
  const requests = stub({ load: async () => stored() });
  requests.failSaveWith(new APIError("METRICS_FORWARD_ENDPOINT_INVALID", undefined, "endpoint must be an http(s) URL", 400));
  const user = renderCard();
  await waitFor(() => assert.equal(endpoint().disabled, false));
  await user.type(endpoint(), "vm:8428");
  await user.click(saveButton());
  assert.ok(await screen.findByText(locale.common.apiError.METRICS_FORWARD_ENDPOINT_INVALID));
});

test("the status shows the write counters, a degraded spool and an unusable stored setting", async () => {
  stub({ load: async () => stored({
    endpoint: "http://vm:8428",
    status: { ...idle, import_url: "http://vm:8428/api/v1/import", forwarded: 120, spooled: 4, replayed: 2, dropped: 3 },
  }) });
  renderCard();
  const counts = tl.counts
    .replace("{{forwarded}}", "120")
    .replace("{{spooled}}", "4")
    .replace("{{replayed}}", "2")
    .replace("{{dropped}}", "3");
  assert.ok(await screen.findByText(counts));
  assert.ok(screen.getByText(tl.state.healthy));
  cleanup();

  stub({ load: async () => stored({
    endpoint: "http://vm:8428",
    status: { ...idle, import_url: "http://vm:8428/api/v1/import", degraded: true, spooled: 9 },
  }) });
  renderCard();
  assert.ok(await screen.findByText(tl.degraded));
  assert.ok(screen.getByText(tl.degradedCounts.replace("{{spooled}}", "9")));
  assert.ok(screen.getByText(tl.state.degraded));
  cleanup();

  stub({ load: async () => stored({ status: { ...idle, setting_error: "metrics_forward header \"A\": decrypt failed" } }) });
  renderCard();
  assert.ok(await screen.findByText(tl.settingError));
  assert.ok(screen.getByText(tl.state.broken));
});

test("a failed load is reported and can be retried; a viewer cannot save", async () => {
  let fail = true;
  const requests = stub({ load: async () => {
    if (fail) throw new Error("settings offline");
    return stored({ endpoint: "http://vm:8428" });
  } });
  const user = renderCard();
  assert.ok(await screen.findByText(/settings offline/));
  assert.equal((saveButton() as HTMLButtonElement).disabled, true);
  fail = false;
  await user.click(screen.getByRole("button", { name: locale.common.actions.retry }));
  await waitFor(() => assert.equal(endpoint().value, "http://vm:8428"));
  assert.equal(requests.loads(), 2);
  cleanup();

  stub({ role: "user", load: async () => stored({ endpoint: "http://vm:8428" }) });
  renderCard();
  assert.ok(await screen.findByText(tl.adminOnly));
  await waitFor(() => assert.equal(endpoint().value, "http://vm:8428"));
  assert.equal(endpoint().disabled, true);
  assert.equal((saveButton() as HTMLButtonElement).disabled, true);
});
