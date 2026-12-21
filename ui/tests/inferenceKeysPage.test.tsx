import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

const closeChannels = trackMessageChannels();
const { i18n, locale } = await createI18n(["apikeys"]);
const { cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { MemoryRouter } = await import("react-router-dom");
const { api } = await import("../src/api.ts");
const { analyticsApi } = await import("../src/analyticsApi.ts");
const { formatTime } = await import("../src/i18n/datetime.ts");
const { APIError } = await import("../src/apiError.ts");
const { default: APIKeysPage } = await import("../src/pages/APIKeysPage.tsx");
const { toast, Toaster } = await import("../src/components/ui/toast.tsx");
const k = locale.apikeys;
type ExpiryPolicy = import("../src/api.ts").ApiKeyExpiryPolicy;
const expiryPolicy: ExpiryPolicy = { min_exclusive: "2000-01-01T00:00:00Z", max_inclusive: "2099-01-01T00:00:00Z" };
const original = { apiKeys: api.apiKeys, platformTokens: api.platformTokens, createApiKey: api.createApiKey, revokeApiKey: api.revokeApiKey, setApiKeyScope: api.setApiKeyScope, renewApiKey: api.renewApiKey, setApiKeySuspension: api.setApiKeySuspension, setApiKeyAdmission: api.setApiKeyAdmission, deployments: api.deployments };
const all = { all_deployments: true, deployments: [] };
// The server's scope rule (PUT /apikeys/{prefix}/scope, POST /apikeys):
// "all" with IDs, or "some" without, is a 400 API_KEY_SCOPE_INVALID.
function checkScope(scope?: import("../src/api.ts").ApiKeyScope) {
  if (scope && scope.all_deployments === scope.deployment_ids.length > 0) throw new Error("API_KEY_SCOPE_INVALID");
}
const originalKeyUsage = analyticsApi.keyUsage;
const originalKeyQuality = analyticsApi.keyQuality;
const deployments = [
  { id: 7, name: "qwen", served_name: "qwen-chat" },
  { id: 9, name: "llama", served_name: "llama" },
] as unknown as import("../src/api.ts").Deployment[];
function setup(items: import("../src/api.ts").ApiKey[] = [], qualityItems: import("../src/analyticsApi.ts").KeyQuality[] = [], qualityError?: Error, policy?: ExpiryPolicy, createAdmission = false) {
  api.apiKeys = async () => ({ items, total: items.length, expiry_policy: policy, ...(createAdmission ? { create_admission: true } : {}) });
  api.platformTokens = async () => ({ items: [], total: 0 });
  analyticsApi.keyUsage = async () => ({ items: [], time_zone: "UTC" });
  analyticsApi.keyQuality = async () => {
    if (qualityError) throw qualityError;
    return { items: qualityItems, time_zone: "UTC" };
  };
  api.deployments = async () => ({ items: deployments, total: deployments.length });
  const created: string[] = [];
  api.createApiKey = async (name) => {
    created.push(name);
    return { key: "gw-ONE_TIME_SECRET", name };
  };
  render(<MemoryRouter><I18nextProvider i18n={i18n}><APIKeysPage /><Toaster /></I18nextProvider></MemoryRouter>);
  return { created, user: userEvent.setup(), setExpiryPolicy: (next?: ExpiryPolicy) => { policy = next; } };
}
afterEach(() => { cleanup(); dom.window.localStorage.clear(); toast.dismiss(); Object.assign(api, original); analyticsApi.keyUsage = originalKeyUsage; analyticsApi.keyQuality = originalKeyQuality; });
after(() => closeChannels());


for (const restore of [false, true]) {
  test(`a committed ${restore ? "restoration" : "renewal"} is confirmed after its response is lost`, async () => {
    const minimum = new Date(2030, 0, 1);
    const items: import("../src/api.ts").ApiKey[] = [{
      id: 12, name: "response-lost", prefix: "gw-response0", created_at: "2026-12-09T00:00:00Z",
      status: restore ? "expired" : "active", expires_at: minimum.toISOString(), ...all,
      actions: { edit_scope: true, edit_priority: true, revoke: true, suspend: false, resume: false,
        renew_expiry: { ...expiryPolicy, min_exclusive: minimum.toISOString(), requires_confirmation: restore } },
    }];
    const { user } = setup(items, [], undefined, expiryPolicy);
    let writes = 0;
    api.renewApiKey = async (prefix, expiresAt, confirmed) => {
      writes++;
      assert.equal(prefix, items[0].prefix);
      assert.equal(confirmed, restore);
      items[0] = { ...items[0], status: "active", expires_at: expiresAt };
      throw new TypeError("Failed to fetch");
    };
    const action = restore ? k.renew.restore : k.renew.extend;
    await user.click(await screen.findByRole("button", { name: action }));
    const dialog = within(await screen.findByRole("dialog"));
    if (restore) await user.click(dialog.getByRole("checkbox", { name: k.renew.confirm }));
    await user.click(dialog.getByRole("button", { name: action }));
    assert.ok(await screen.findByText(k.renew.saved));
    await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
    assert.equal(writes, 1);
    assert.equal(items[0].expires_at, new Date(2030, 0, 2).toISOString());
  });
}

for (const restore of [false, true]) {
  test(`retry reconciles a committed ${restore ? "restoration" : "renewal"} after readback recovers`, async () => {
    const minimum = new Date(2030, 0, 1);
    const items: import("../src/api.ts").ApiKey[] = [{
      id: 12, name: "retry", prefix: "gw-retry0000", created_at: "2026-12-09T00:00:00Z",
      status: restore ? "expired" : "active", expires_at: minimum.toISOString(), ...all,
      actions: { edit_scope: true, edit_priority: true, revoke: true, suspend: false, resume: false,
        renew_expiry: { ...expiryPolicy, min_exclusive: minimum.toISOString(), requires_confirmation: restore } },
    }];
    const { user } = setup(items, [], undefined, expiryPolicy);
    const readback = api.apiKeys;
    let writes = 0;
    api.renewApiKey = async (_prefix, expiresAt) => {
      writes++;
      if (writes === 1) {
        items[0] = { ...items[0], status: "active", expires_at: expiresAt };
        api.apiKeys = async () => { throw new TypeError("offline"); };
        throw new TypeError("Failed to fetch");
      }
      throw new APIError(restore ? "API_KEY_EXPIRY_STATE" : "API_KEY_EXPIRY_INVALID", undefined, "already applied", restore ? 409 : 400);
    };
    const action = restore ? k.renew.restore : k.renew.extend;
    await user.click(await screen.findByRole("button", { name: action }));
    const dialog = within(await screen.findByRole("dialog"));
    if (restore) await user.click(dialog.getByRole("checkbox", { name: k.renew.confirm }));
    await user.click(dialog.getByRole("button", { name: action }));
    assert.ok(await dialog.findByText(k.renew.unconfirmed));
    assert.equal(screen.queryByText(k.renew.saved), null);
    api.apiKeys = readback;
    await user.click(dialog.getByRole("button", { name: action }));
    assert.ok(await screen.findByText(k.renew.saved));
    await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
    assert.equal(writes, 2);
  });
}

for (const outcome of ["revoked", "different-deadline", "different-id", "unreachable"] as const) {
  test(`renewal readback cannot report success when the result is ${outcome}`, async () => {
    const minimum = new Date(2030, 0, 1);
    const items: import("../src/api.ts").ApiKey[] = [{
      id: 12, name: "uncertain", prefix: "gw-uncertain", created_at: "2026-12-09T00:00:00Z",
      status: "active", expires_at: minimum.toISOString(), ...all,
      actions: { edit_scope: true, edit_priority: true, revoke: true, suspend: false, resume: false,
        renew_expiry: { ...expiryPolicy, min_exclusive: minimum.toISOString(), requires_confirmation: false } },
    }];
    const { user } = setup(items, [], undefined, expiryPolicy);
    api.renewApiKey = async (_prefix, expiresAt) => {
      if (outcome === "unreachable") api.apiKeys = async () => { throw new TypeError("offline"); };
      else items[0] = { ...items[0], id: outcome === "different-id" ? 13 : 12,
        status: outcome === "revoked" ? "revoked" : "active",
        expires_at: outcome === "different-deadline" ? new Date(2030, 0, 3).toISOString() : expiresAt };
      throw new APIError("API_KEY_EXPIRY_STATE", undefined, "changed", 409);
    };
    await user.click(await screen.findByRole("button", { name: k.renew.extend }));
    const dialog = within(await screen.findByRole("dialog"));
    await user.click(dialog.getByRole("button", { name: k.renew.extend }));
    assert.ok(await dialog.findByRole("alert"));
    assert.equal(screen.queryByText(k.renew.saved), null);
    if (outcome === "unreachable") assert.ok(dialog.getByText(k.renew.unconfirmed));
    else assert.equal((dialog.getByRole("button", { name: k.renew.extend }) as HTMLButtonElement).disabled, true);
  });
}

test("a renewal range with no later calendar date explains the limit and cannot submit", async () => {
  const minimum = new Date(2036, 11, 6, 9);
  const maximum = new Date(2036, 11, 6, 10);
  const { user } = setup([{
    name: "near-limit", prefix: "gw-nearlimit", created_at: "2026-12-09T00:00:00Z", status: "active", ...all,
    actions: { edit_scope: true, edit_priority: true, revoke: true, suspend: false, resume: false,
      renew_expiry: { min_exclusive: minimum.toISOString(), max_inclusive: maximum.toISOString(), requires_confirmation: false } },
  }], [], undefined, expiryPolicy);
  let writes = 0;
  api.renewApiKey = async () => { writes++; };
  await user.click(await screen.findByRole("button", { name: k.renew.extend }));
  const dialog = within(await screen.findByRole("dialog"));
  assert.ok(dialog.getByText(k.renew.noDate));
  assert.equal(dialog.queryByLabelText(k.expiry.date), null);
  const submit = dialog.getByRole("button", { name: k.renew.extend }) as HTMLButtonElement;
  assert.equal(submit.disabled, true);
  await user.click(submit);
  assert.equal(writes, 0);
});

test("a renewable inference token uses the server's later-date bounds and retries a failed save", async () => {
  const old = new Date(2030, 2, 10);
  const next = new Date(2030, 2, 11);
  const { user } = setup([
    { name: "active", prefix: "gw-active000", created_at: "2026-12-09T00:00:00Z", expires_at: old.toISOString(), status: "active", ...all,
      actions: { edit_scope: true, edit_priority: true, revoke: true, suspend: false, resume: false,
        renew_expiry: { ...expiryPolicy, min_exclusive: old.toISOString(), requires_confirmation: false } } },
    { name: "permanent", prefix: "gw-always000", created_at: "2026-12-09T00:00:00Z", expires_at: null, status: "active", ...all },
  ], [], undefined, expiryPolicy);
  const calls: Parameters<typeof api.renewApiKey>[] = [];
  api.renewApiKey = async (...args) => {
    calls.push(args);
    if (calls.length === 1) throw new Error("temporarily unavailable");
  };
  const open = await screen.findByRole("button", { name: k.renew.extend });
  assert.equal(screen.getAllByRole("button", { name: k.renew.extend }).length, 1);
  await user.click(open);
  const dialog = within(await screen.findByRole("dialog"));
  const input = dialog.getByLabelText(k.expiry.date) as HTMLInputElement;
  const submit = dialog.getByRole("button", { name: k.renew.extend });
  assert.equal(input.min, "2030-03-10");
  assert.equal(input.value, "2030-03-10");
  assert.equal(dialog.queryByRole("radio", { name: k.expiry.noExpiry }), null);
  fireEvent.change(input, { target: { value: "2030-03-09" } });
  await user.click(submit);
  assert.ok(await dialog.findByText(k.expiry.invalid));
  assert.deepEqual(calls, []);
  fireEvent.change(input, { target: { value: "2030-03-10" } });
  await user.click(submit);
  assert.ok(await dialog.findByText("temporarily unavailable"));
  assert.equal(input.value, "2030-03-10");
  await user.click(submit);
  assert.ok(await screen.findByText(k.renew.saved));
  assert.deepEqual(calls, Array.from({ length: 2 }, () => ["gw-active000", next.toISOString(), false]));
});

test("restoring an expired token requires the user's explicit keyboard confirmation", async () => {
  const minimum = new Date(2030, 0, 1);
  const { user } = setup([
    { name: "expired", prefix: "gw-expired00", created_at: "2026-12-09T00:00:00Z", expires_at: "2026-12-10T00:00:00Z", status: "expired", ...all,
      actions: { edit_scope: true, edit_priority: true, revoke: true, suspend: false, resume: false,
        renew_expiry: { ...expiryPolicy, min_exclusive: minimum.toISOString(), requires_confirmation: true } } },
  ], [], undefined, expiryPolicy);
  const calls: Parameters<typeof api.renewApiKey>[] = [];
  api.renewApiKey = async (...args) => { calls.push(args); };
  await user.click(await screen.findByRole("button", { name: k.renew.restore }));
  const dialog = within(await screen.findByRole("dialog"));
  const submit = dialog.getByRole("button", { name: k.renew.restore }) as HTMLButtonElement;
  assert.equal(submit.disabled, true);
  await user.click(submit);
  assert.deepEqual(calls, []);
  const confirm = dialog.getByRole("checkbox", { name: k.renew.confirm });
  confirm.focus();
  await user.keyboard(" ");
  assert.equal(submit.disabled, false);
  submit.focus();
  await user.keyboard("{Enter}");
  assert.ok(await screen.findByText(k.renew.saved));
  assert.deepEqual(calls, [["gw-expired00", new Date(2030, 0, 2).toISOString(), true]]);
});

test("legacy ownership explains explicit reissue without assigning historical keys to the current user", async () => {
  const { user } = setup([
    { name: "historical", prefix: "gw-legacy000", user_id: 0, created_at: "2026-10-01T00:00:00Z", ...all },
    { name: "personal", prefix: "gw-personal0", user_id: 7, created_at: "2026-11-18T00:00:00Z", ...all },
  ]);
  const help = await screen.findByRole("button", { name: "Legacy token ownership" });
  assert.equal(screen.getAllByRole("button", { name: "Legacy token ownership" }).length, 1);
  await user.hover(help);
  assert.ok(await screen.findByText("This token has no recorded user. Create a personal replacement, then ask an administrator to revoke the old token. Its old batches stay with the old token."));
});

test("inference usage example declares JSON while preserving its authentication and request body", async () => {
  setup();
  const command = screen.getByText((_, element) => element?.tagName === "PRE" && !!element.textContent?.includes("/v1/chat/completions")).textContent ?? "";
  assert.ok(command.startsWith(`curl ${window.location.origin}/v1/chat/completions`));
  assert.ok(command.includes('-H "Content-Type: application/json"'));
  assert.ok(command.includes('-H "Authorization: Bearer <key>"'));
  const payload = command.match(/-d '([^']+)'/)?.[1];
  assert.ok(payload, "the example includes a JSON request body");
  assert.deepEqual(JSON.parse(payload), { model: "<served_name>", messages: [{ role: "user", content: "hi" }] });
});

test("empty and whitespace inference token names do not mutate or reject outside the field", async () => {
  const { created, user } = setup();
  await user.click(screen.getByRole("button", { name: k.create.button }));
  const dialog = await screen.findByRole("dialog");
  for (const name of ["", "   "]) {
    const input = within(dialog).getByRole("textbox");
    await user.clear(input);
    if (name) await user.type(input, name);
    await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
    assert.ok(await within(dialog).findByText(k.create.nameRequired));
    assert.equal(created.length, 0);
  }
});

test("keyboard creation remains single-flight and preserves the API name value", async () => {
  const { user } = setup();
  let calls = 0;
  let release!: () => void;
  const pending = new Promise<void>((resolve) => { release = resolve; });
  api.createApiKey = async (name) => {
    calls++;
    assert.equal(name, "my-app");
    await pending;
    return { key: "gw-ONE_TIME_SECRET", name };
  };
  await user.click(screen.getByRole("button", { name: k.create.button }));
  const dialog = await screen.findByRole("dialog");
  const input = within(dialog).getByRole("textbox");
  await user.type(input, "my-app");
  fireEvent.keyDown(input, { key: "Enter", code: "Enter", keyCode: 13 });
  fireEvent.keyDown(input, { key: "Enter", code: "Enter", keyCode: 13 });
  await waitFor(() => assert.equal(calls, 1));
  release();
  assert.ok(await screen.findByText("gw-ONE_TIME_SECRET"));
});

test("a legacy server keeps the existing creation form without an expiry field", async () => {
  const { user } = setup();
  await screen.findByText(k.empty);
  await user.click(screen.getByRole("button", { name: k.create.button }));
  const dialog = await screen.findByRole("dialog");
  assert.equal(within(dialog).queryByRole("radio", { name: k.expiry.onDate }), null);
});

test("manually selecting no expiry hides the date and omits the deadline", async () => {
  const { user } = setup([], [], undefined, expiryPolicy);
  const sent: (string | undefined)[] = [];
  api.createApiKey = async (name, scope, deadline) => {
    checkScope(scope);
    sent.push(deadline);
    return { key: "gw-NO_EXPIRY_SECRET", name };
  };
  await screen.findByText(k.empty);
  await user.click(screen.getByRole("button", { name: k.create.button }));
  const dialog = await screen.findByRole("dialog");
  const never = within(dialog).getByRole("radio", { name: k.expiry.noExpiry });
  assert.equal(never.getAttribute("aria-checked"), "false");
  await user.click(never);
  assert.equal(never.getAttribute("aria-checked"), "true");
  assert.equal(within(dialog).queryByLabelText(k.expiry.date), null);
  await user.type(within(dialog).getByRole("textbox", { name: k.table.name }), "permanent");
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  assert.ok(await screen.findByText("gw-NO_EXPIRY_SECRET"));
  assert.deepEqual(sent, [undefined]);
});

test("losing expiry support cannot silently turn a draft into a permanent token", async () => {
  const { created, user, setExpiryPolicy } = setup([], [], undefined, expiryPolicy);
  await screen.findByText(k.empty);
  await user.click(screen.getByRole("button", { name: k.create.button }));
  const dialog = await screen.findByRole("dialog");
  await user.type(within(dialog).getByRole("textbox", { name: k.table.name }), "temporary");
  assert.ok(await within(dialog).findByLabelText(k.expiry.date));
  setExpiryPolicy(undefined);
  Object.defineProperty(document, "hidden", { configurable: true, value: false });
  try {
    fireEvent(document, new dom.window.Event("visibilitychange"));
  } finally {
    Reflect.deleteProperty(document, "hidden");
  }
  await waitFor(() => assert.ok(!within(dialog).queryByLabelText(k.expiry.date)));
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  assert.ok(await screen.findByText(k.expiry.unavailable));
  assert.deepEqual(created, []);
});

test("the default date mode requires a value and submits the next local midnight as a UTC instant", async () => {
  const selected = new Date(2030, 2, 10);
  const deadline = new Date(2030, 2, 11);
  const { user } = setup([], [], undefined, {
    min_exclusive: new Date(2030, 2, 9).toISOString(),
    max_inclusive: deadline.toISOString(),
  });
  const sent: { path: string; method: string | undefined; body: unknown }[] = [];
  api.createApiKey = original.createApiKey;
  const fetch = globalThis.fetch;
  globalThis.fetch = async (url, init) => {
    if (url !== "/api/v1/apikeys" || init?.method !== "POST") return fetch(url, init);
    const body = JSON.parse(String(init.body));
    sent.push({ path: String(url), method: init.method, body });
    return Response.json({ key: "gw-EXPIRING_SECRET", name: body.name });
  };
  try {
    await screen.findByText(k.empty);
    await user.click(screen.getByRole("button", { name: k.create.button }));
    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByRole("textbox", { name: k.table.name }), "temporary");
    assert.equal(within(dialog).getByRole("radio", { name: k.expiry.onDate }).getAttribute("aria-checked"), "true");
    const input = await within(dialog).findByLabelText(k.expiry.date);
    assert.equal((input as HTMLInputElement).value, "2030-03-09");
    assert.equal(input.getAttribute("type"), "date");
    assert.equal(input.getAttribute("min"), "2030-03-09");
    assert.equal(input.getAttribute("max"), "2030-03-10");
    fireEvent.change(input, { target: { value: "" } });
    await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
    assert.ok(await within(dialog).findByText(k.expiry.required));
    assert.deepEqual(sent, []);
    fireEvent.change(input, { target: { value: "2030-03-11" } });
    await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
    assert.ok(await within(dialog).findByText(k.expiry.invalid));
    assert.deepEqual(sent, []);
    fireEvent.change(input, { target: { value: formatTime(selected).slice(0, 10) } });
    assert.ok(await within(dialog).findByText(new RegExp(formatTime(deadline))));
    await user.click(within(dialog).getByRole("radio", { name: k.expiry.onDate }));
    assert.equal((input as HTMLInputElement).value, "2030-03-10");
    await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
    assert.ok(await screen.findByText("gw-EXPIRING_SECRET"));
    assert.deepEqual(sent, [{
      path: "/api/v1/apikeys",
      method: "POST",
      body: { name: "temporary", all_deployments: true, deployment_ids: [], expires_at: deadline.toISOString() },
    }]);
  } finally {
    globalThis.fetch = fetch;
  }
});

test("expiry rows show server status, local time, and the allowed actions", async () => {
  const deadline = "2000-01-02T12:34:00Z";
  const actions = { edit_scope: false, edit_priority: false, revoke: true, suspend: false, resume: false };
  const base = { created_at: "2000-01-01T00:00:00Z", priority: { class: "", ceiling: "", policy: "" }, ...all };
  setup([
    { ...base, name: "still-active", prefix: "gw-active", expires_at: deadline, remaining_seconds: 4 * 86400 + 7200, status: "active", actions },
    { ...base, name: "expired", prefix: "gw-expired", expires_at: deadline, status: "expired", actions },
    { ...base, name: "permanent", prefix: "gw-permanent", expires_at: null, status: "active", actions },
  ], [], undefined, expiryPolicy);
  const active = within((await screen.findByText("still-active")).closest("tr")!);
  assert.ok(active.getByText(k.status.active));
  assert.ok(active.getByText(formatTime(deadline)));
  assert.ok(active.getByText("4d 2h left"));
  const expired = within(screen.getByText("gw-expired").closest("tr")!);
  assert.ok(expired.getByText(k.status.expired));
  assert.equal(expired.queryByText(/left/), null);
  assert.ok(expired.getByRole("button", { name: k.actions.revoke }));
  assert.equal(expired.queryByRole("button", { name: i18n.t("apikeys:config.editAria", { name: "expired" }) }), null);
  assert.ok(within(screen.getByText("permanent").closest("tr")!).getByText(k.expiry.noExpiry));
});

test("suspending an inference token is confirmed, single-flight, and refreshed", async () => {
  const items: import("../src/api.ts").ApiKey[] = [{
    name: "susceptible-app", prefix: "gw-suspend00", created_at: "2026-12-09T00:00:00Z",
    status: "active", suspended_at: undefined, ...all,
    actions: { edit_scope: false, edit_priority: false, revoke: false, suspend: true, resume: false },
  }];
  const { user } = setup(items, [], undefined, expiryPolicy);
  let reads = 0;
  const read = api.apiKeys;
  api.apiKeys = async () => {
    reads++;
    return read();
  };
  const calls: [string, boolean][] = [];
  api.setApiKeySuspension = async (...args) => {
    calls.push(args);
    items[0] = {
      ...items[0], status: "suspended", suspended_at: "2026-12-09T08:30:00Z",
      actions: { ...items[0].actions!, suspend: false, resume: true },
    };
  };
  const row = (await screen.findByText("susceptible-app")).closest("tr")!;
  await user.click(within(row).getByRole("button", { name: k.suspension.suspend }));
  assert.ok(await screen.findByText(i18n.t("apikeys:suspension.suspendConfirm", { name: "susceptible-app" })));
  const readsBefore = reads;
  await user.click(screen.getAllByRole("button", { name: k.suspension.suspend }).at(-1)!);
  assert.ok(await screen.findByText(k.suspension.success));
  await waitFor(() => assert.equal(reads, readsBefore + 1));
  assert.deepEqual(calls, [["gw-suspend00", true]]);
  const updated = within((await screen.findByText("susceptible-app")).closest("tr")!);
  assert.ok(updated.getByText(k.status.suspended));
  assert.ok(updated.getByRole("button", { name: k.suspension.resume }));
  assert.equal(updated.queryByRole("button", { name: k.suspension.suspend }), null);
});

test("resuming a suspended inference token uses the original prefix", async () => {
  const items: import("../src/api.ts").ApiKey[] = [{
    name: "paused-app", prefix: "gw-resume000", created_at: "2026-12-09T00:00:00Z",
    status: "suspended", suspended_at: "2026-12-09T08:30:00Z", ...all,
    actions: { edit_scope: false, edit_priority: false, revoke: false, suspend: false, resume: true },
  }];
  const { user } = setup(items, [], undefined, expiryPolicy);
  const calls: [string, boolean][] = [];
  api.setApiKeySuspension = async (...args) => {
    calls.push(args);
    items[0] = {
      ...items[0], status: "active", suspended_at: undefined,
      actions: { ...items[0].actions!, suspend: true, resume: false },
    };
  };
  const row = (await screen.findByText("paused-app")).closest("tr")!;
  await user.click(within(row).getByRole("button", { name: k.suspension.resume }));
  assert.ok(await screen.findByText(i18n.t("apikeys:suspension.resumeConfirm", { name: "paused-app" })));
  await user.click(screen.getAllByRole("button", { name: k.suspension.resume }).at(-1)!);
  assert.ok(await screen.findByText(k.suspension.success));
  assert.deepEqual(calls, [["gw-resume000", false]]);
  assert.ok(within((await screen.findByText("paused-app")).closest("tr")!).getByText(k.status.active));
});

test("a refused suspension change explains the failure without claiming success", async () => {
  const items: import("../src/api.ts").ApiKey[] = [{
    name: "racing-app", prefix: "gw-race00000", created_at: "2026-12-09T00:00:00Z",
    status: "active", ...all,
    actions: { edit_scope: false, edit_priority: false, revoke: false, suspend: true, resume: false },
  }];
  const { user } = setup(items, [], undefined, expiryPolicy);
  let reads = 0;
  const read = api.apiKeys;
  api.apiKeys = async () => {
    reads++;
    return read();
  };
  let calls = 0;
  api.setApiKeySuspension = async () => {
    calls++;
    throw new Error("token state changed");
  };
  const row = (await screen.findByText("racing-app")).closest("tr")!;
  // antd's static message may still be in its jsdom leave animation from an
  // earlier test, so prove this click did not add a success toast.
  const successBefore = screen.queryAllByText(k.suspension.success).length;
  await user.click(within(row).getByRole("button", { name: k.suspension.suspend }));
  const readsBefore = reads;
  await user.click(screen.getAllByRole("button", { name: k.suspension.suspend }).at(-1)!);
  assert.ok(await screen.findByText(i18n.t("apikeys:suspension.failed", { detail: "token state changed" })));
  assert.equal(screen.queryAllByText(k.suspension.success).length, successBefore);
  await waitFor(() => assert.equal(reads, readsBefore));
  assert.equal(calls, 1);
});

test("server refusal preserves the inference token draft and allows a corrected retry", async () => {
  const { user } = setup();
  api.createApiKey = async () => { throw new Error("database is read-only"); };
  await user.click(screen.getByRole("button", { name: k.create.button }));
  const dialog = await screen.findByRole("dialog");
  const input = within(dialog).getByRole("textbox");
  await user.type(input, "retained");
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  assert.ok(await screen.findByText(/database is read-only/));
  assert.equal((input as HTMLInputElement).value, "retained");
  api.createApiKey = async (name) => ({ key: "gw-RETRIED_SECRET", name });
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  assert.ok(await screen.findByText("gw-RETRIED_SECRET"));
});

test("revoke confirmation names the token and warns that the last token closes the gateway", async () => {
  const { user } = setup([{ name: "production-app", prefix: "gw-production", created_at: "2026-10-13T00:00:00Z", ...all }]);
  const row = (await screen.findByText("production-app")).closest("tr")!;
  await user.click(within(row).getByRole("button", { name: k.actions.revoke }));
  const text = i18n.t("apikeys:revoke.confirm", { name: "production-app" });
  assert.match(text, /production-app/);
  assert.match(text, /lose access/);
  // Revoking the last token closes /v1; it does not open it to anonymous callers.
  assert.match(text, /no active tokens remain.*refuses every \/v1 request/);
  assert.doesNotMatch(text, /anonymous access/);
  assert.ok(await screen.findByText(text));
});

test("revoking calls the API once and a revoked token is hidden until asked for", async () => {
  const revoked: string[] = [];
  const items: import("../src/api.ts").ApiKey[] = [
    { name: "live-app", prefix: "gw-live00000", created_at: "2026-10-13T00:00:00Z", ...all },
    { name: "old-app", prefix: "gw-old000000", created_at: "2026-10-01T00:00:00Z", revoked_at: "2026-10-20T08:00:00Z", ...all },
  ];
  const { user } = setup(items);
  api.revokeApiKey = async (prefix) => { revoked.push(prefix); };
  const row = (await screen.findByText("live-app")).closest("tr")!;
  assert.ok(within(row).getByText(k.status.active));
  assert.equal(screen.queryByText("old-app"), null);
  const toggle = screen.getByRole("switch", { name: i18n.t("apikeys:showRevoked", { count: 1 }) });
  await user.click(toggle);
  const old = (await screen.findByText("old-app")).closest("tr")!;
  assert.ok(within(old).getByText(k.status.revoked));
  assert.equal(within(old).queryByRole("button", { name: k.actions.revoke }), null);
  await user.click(within(row).getByRole("button", { name: k.actions.revoke }));
  // The confirmation's own button is the last one with that name.
  await waitFor(() => assert.ok(screen.getAllByRole("button", { name: k.actions.revoke }).length > 1));
  await user.click(screen.getAllByRole("button", { name: k.actions.revoke }).at(-1)!);
  await waitFor(() => assert.deepEqual(revoked, ["gw-live00000"]));
});

test("without revoked tokens there is no revoked toggle", async () => {
  setup([{ name: "live-app", prefix: "gw-live00000", created_at: "2026-10-13T00:00:00Z", ...all }]);
  await screen.findByText("live-app");
  assert.equal(screen.queryByRole("switch"), null);
});

test("the scope column shows all services, the chosen ones, or none left", async () => {
  setup([
    { name: "open-app", prefix: "gw-open00000", created_at: "2026-10-13T00:00:00Z", ...all },
    { name: "scoped-app", prefix: "gw-scope0000", created_at: "2026-10-13T00:00:00Z", all_deployments: false, deployments: [
      { id: 7, name: "qwen", served_name: "qwen-chat" }, { id: 9, name: "llama", served_name: "llama" }, { id: 11, name: "glm", served_name: "glm" },
    ] },
    { name: "orphan-app", prefix: "gw-orphan000", created_at: "2026-10-13T00:00:00Z", all_deployments: false, deployments: [] },
  ]);
  const row = async (name: string) => (await screen.findByText(name)).closest("tr")!;
  assert.ok(within(await row("open-app")).getByText(k.scope.all));
  const scoped = await row("scoped-app");
  assert.ok(within(scoped).getByText("qwen-chat"));
  assert.ok(within(scoped).getByText("llama"));
  assert.equal(within(scoped).queryByText("glm"), null);
  assert.ok(within(scoped).getByText(i18n.t("apikeys:scope.more", { count: 1 })));
  assert.ok(within(await row("orphan-app")).getByText(k.scope.noneLeft));
});

test("creating defaults to all services and a limited token needs at least one", async () => {
  const { user } = setup();
  const sent: unknown[] = [];
  api.createApiKey = async (name, scope) => { checkScope(scope); sent.push({ name, scope }); return { key: "gw-SCOPED_SECRET", name }; };
  await user.click(screen.getByRole("button", { name: k.create.button }));
  let dialog = await screen.findByRole("dialog");
  await user.type(within(dialog).getByRole("textbox"), "everything");
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  await screen.findByText("gw-SCOPED_SECRET");
  assert.deepEqual(sent, [{ name: "everything", scope: { all_deployments: true, deployment_ids: [] } }]);
  cleanup();

  setup();
  sent.length = 0;
  api.createApiKey = async (name, scope) => { checkScope(scope); sent.push({ name, scope }); return { key: "gw-SCOPED_SECRET", name }; };
  await user.click(screen.getByRole("button", { name: k.create.button }));
  dialog = await screen.findByRole("dialog");
  await user.type(within(dialog).getByRole("textbox"), "limited");
  await user.click(within(dialog).getByRole("radio", { name: k.scope.some }));
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  assert.ok(await within(dialog).findByText(k.scope.required));
  assert.equal(sent.length, 0);
  // Pick a service with the keyboard: open the list, then Enter.
  const combo = within(dialog).getByRole("combobox", { name: k.scope.pick });
  fireEvent.mouseDown(combo);
  await screen.findByText("qwen (qwen-chat)", { selector: ".ant-select-item-option-content" });
  fireEvent.keyDown(combo, { key: "Enter", keyCode: 13 });
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  await waitFor(() => assert.deepEqual(sent, [{ name: "limited", scope: { all_deployments: false, deployment_ids: [7] } }]));
});

test("editing a token's scope starts from its current one and saves the new one", async () => {
  const { user } = setup([{ name: "scoped-app", prefix: "gw-scope0000", created_at: "2026-10-13T00:00:00Z", all_deployments: false, deployments: [{ id: 7, name: "qwen", served_name: "qwen-chat" }] }]);
  const calls: unknown[] = [];
  let fail = true;
  api.setApiKeyScope = async (prefix, scope) => {
    checkScope(scope);
    calls.push({ prefix, scope });
    if (fail) throw new Error("deployment vanished");
    return { name: "scoped-app", prefix, created_at: "2026-10-13T00:00:00Z", ...all };
  };
  const row = (await screen.findByText("scoped-app")).closest("tr")!;
  await user.click(within(row).getByRole("button", { name: i18n.t("apikeys:config.editAria", { name: "scoped-app" }) }));
  const dialog = await screen.findByRole("dialog");
  assert.ok((within(dialog).getByRole("radio", { name: k.scope.some }) as HTMLInputElement).checked);
  assert.ok(await within(dialog).findByText("qwen (qwen-chat)"));
  await user.click(within(dialog).getByRole("radio", { name: k.scope.all }));
  await user.click(within(dialog).getByRole("button", { name: k.actions.save }));
  assert.ok(await screen.findByText(/deployment vanished/));
  assert.ok(screen.getByRole("dialog"), "a refused save keeps the dialog open");
  fail = false;
  await user.click(within(dialog).getByRole("button", { name: k.actions.save }));
  // antd keeps a closing dialog mounted through its exit animation; the
  // success notice is what says the save went through.
  assert.ok(await screen.findByText(k.config.saved));
  assert.deepEqual(calls, [
    { prefix: "gw-scope0000", scope: { all_deployments: true, deployment_ids: [] } },
    { prefix: "gw-scope0000", scope: { all_deployments: true, deployment_ids: [] } },
  ]);
});

test("editing a token's configuration saves scope and admission limits from the one dialog", async () => {
  const item: import("../src/api.ts").ApiKey = {
    name: "tuned-app", prefix: "gw-tuned0000", created_at: "2026-10-13T00:00:00Z", ...all,
    max_concurrent: 4, max_rpm: 60,
    actions: { edit_scope: true, edit_priority: false, revoke: true, suspend: false, resume: false, edit_admission: true },
  };
  const { user } = setup([item]);
  const calls: unknown[] = [];
  api.setApiKeyScope = async (prefix, scope) => {
    checkScope(scope);
    calls.push({ prefix, scope });
    return item;
  };
  api.setApiKeyAdmission = async (prefix, maxConcurrent, maxRPM) => {
    calls.push({ prefix, maxConcurrent, maxRPM });
    return item;
  };
  const row = (await screen.findByText("tuned-app")).closest("tr")!;
  const actionsCell = row.lastElementChild!;
  const labels = [...actionsCell.querySelectorAll("button")].map((button) => button.getAttribute("aria-label") ?? "");
  const configLabel = i18n.t("apikeys:config.editAria", { name: "tuned-app" });
  // One entry point: admission is not a second icon beside the config button.
  assert.equal(labels.filter((label) => /admission/i.test(label)).length, 0);
  const config = [...actionsCell.querySelectorAll("button")].find((button) => button.getAttribute("aria-label") === configLabel);
  assert.ok(config, "the row keeps a single configuration button");
  await user.click(config);
  const dialog = await screen.findByRole("dialog");
  const numbers = within(dialog).getAllByRole("spinbutton") as HTMLInputElement[];
  assert.deepEqual(numbers.map((input) => input.value), ["4", "60"]);
  fireEvent.change(numbers[1], { target: { value: "120" } });
  await user.click(within(dialog).getByRole("button", { name: k.actions.save }));
  assert.ok(await screen.findByText(k.config.saved));
  assert.deepEqual(calls, [
    { prefix: "gw-tuned0000", scope: { all_deployments: true, deployment_ids: [] } },
    { prefix: "gw-tuned0000", maxConcurrent: 4, maxRPM: 120 },
  ]);
});

test("a token without admission rights gets no admission fields in the same dialog", async () => {
  const { user } = setup([{ name: "plain-app", prefix: "gw-plain0000", created_at: "2026-10-13T00:00:00Z", ...all }]);
  const row = (await screen.findByText("plain-app")).closest("tr")!;
  await user.click(within(row).getByRole("button", { name: i18n.t("apikeys:config.editAria", { name: "plain-app" }) }));
  const dialog = await screen.findByRole("dialog");
  assert.equal(within(dialog).queryByText(k.table.admission), null);
  assert.equal(within(dialog).queryAllByRole("spinbutton").length, 0);
});

test("creation with admission rights offers the limit fields and submits them", async () => {
  const { user } = setup([], [], undefined, undefined, true);
  const sent: { name: string; admission?: { max_concurrent: number; max_rpm: number } }[] = [];
  api.createApiKey = async (name, scope, _deadline, admission) => {
    checkScope(scope);
    sent.push({ name, admission });
    return { key: "gw-ADMISSION_SECRET", name };
  };
  await screen.findByText(k.empty);
  await user.click(screen.getByRole("button", { name: k.create.button }));
  const dialog = await screen.findByRole("dialog");
  assert.ok(within(dialog).getByText(k.table.admission));
  const numbers = within(dialog).getAllByRole("spinbutton") as HTMLInputElement[];
  assert.equal(numbers.length, 2);
  await user.type(within(dialog).getByRole("textbox", { name: k.table.name }), "limited-app");
  fireEvent.change(numbers[0], { target: { value: "4" } });
  fireEvent.change(numbers[1], { target: { value: "120" } });
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  assert.ok(await screen.findByText("gw-ADMISSION_SECRET"));
  assert.deepEqual(sent, [{ name: "limited-app", admission: { max_concurrent: 4, max_rpm: 120 } }]);
});

test("creation without admission rights hides the limit fields", async () => {
  const { user } = setup();
  await user.click(screen.getByRole("button", { name: k.create.button }));
  const dialog = await screen.findByRole("dialog");
  assert.equal(within(dialog).queryByText(k.table.admission), null);
  assert.equal(within(dialog).queryAllByRole("spinbutton").length, 0);
});

test("a failed service list keeps all-services usable and says why the list is empty", async () => {
  const { user } = setup();
  api.deployments = async () => { throw new Error("list unavailable"); };
  await user.click(screen.getByRole("button", { name: k.create.button }));
  const dialog = await screen.findByRole("dialog");
  await user.click(within(dialog).getByRole("radio", { name: k.scope.some }));
  assert.ok(await within(dialog).findByText(/list unavailable/));
});

for (const closeWith of ["cancel", "Escape"] as const) {
  for (const draft of ["name", "validation"] as const) {
    test(`closing inference token creation with ${closeWith} clears ${draft} before reopening`, async () => {
      const { created, user } = setup();
      await user.click(screen.getByRole("button", { name: k.create.button }));
      const dialog = await screen.findByRole("dialog");
      if (draft === "name") {
        await user.type(within(dialog).getByRole("textbox"), "discarded-draft");
      }
      await user.click(within(dialog).getByRole("radio", { name: k.scope.some }));
      await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
      assert.ok(await within(dialog).findByText(k.scope.required));
      if (draft === "validation") assert.ok(await within(dialog).findByText(k.create.nameRequired));
      if (closeWith === "cancel") {
        await user.click(within(dialog).getByRole("button", { name: k.actions.cancel }));
      } else {
        fireEvent.keyDown(within(dialog).getByRole("textbox"), { key: "Escape", code: "Escape", keyCode: 27 });
      }
      await user.click(screen.getByRole("button", { name: k.create.button }));
      const reopened = await screen.findByRole("dialog");
      assert.equal((within(reopened).getByRole("textbox") as HTMLInputElement).value, "");
      assert.ok(within(reopened).queryByText(k.create.nameRequired) === null, "name validation is cleared");
      assert.ok(within(reopened).queryByText(k.scope.required) === null, "scope validation is cleared");
      assert.equal((within(reopened).getByRole("radio", { name: k.scope.all }) as HTMLInputElement).checked, true);
      assert.equal(created.length, 0);
    });
  }
}

async function showTTFTColumn(user: ReturnType<typeof userEvent.setup>) {
  assert.equal(screen.queryByRole("columnheader", { name: k.table.ttftP95 }), null);
  await user.click(screen.getAllByRole("button", { name: i18n.t("common:resourceTable.settings") })[0]);
  const drawer = await screen.findByRole("dialog");
  await user.click(within(drawer).getByRole("checkbox", { name: k.table.ttftP95 }));
  await user.keyboard("{Escape}");
  await waitFor(() => assert.equal(screen.queryAllByRole("dialog").length, 0));
  await screen.findByRole("columnheader", { name: k.table.ttftP95 });
}

test("token table shows per-key requests, TTFT p95 and errors when the quality feed arrives", async () => {
  const { user } = setup([
    { name: "ops", prefix: "gw-ops00001", user_id: 7, created_at: "2026-10-01T00:00:00Z", ...all },
    { name: "agent", prefix: "gw-agent001", user_id: 7, created_at: "2026-11-01T00:00:00Z", ...all },
    { name: "idle", prefix: "gw-idle0001", user_id: 7, created_at: "2026-11-20T00:00:00Z", ...all },
  ], [
    { prefix: "gw-ops00001", requests: 18420, error: 0, ttft_p95_ms: 243 },
    { prefix: "gw-agent001", requests: 6913, error: 27, ttft_p95_ms: 1180 },
  ]);
  assert.ok(await screen.findByText(k.table.requests7d));
  await showTTFTColumn(user);
  assert.ok(screen.getByText(k.table.ttftP95));
  assert.ok(screen.getByText(k.table.errors7d));
  assert.ok(screen.getByText("18,420"));
  assert.ok(screen.getByText("0.24 s"));
  assert.ok(screen.getByText("6,913"));
  assert.ok(screen.getByText("1.18 s"));
  assert.ok(screen.getByText("27"));
  // A key with no quality record shows dashes rather than fabricated zeros.
  assert.ok(screen.getAllByText("—").length >= 3);
});

test("every column centers its header and its cells", async () => {
  setup([{ name: "ops", prefix: "gw-ops00001", created_at: "2026-10-01T00:00:00Z", ...all }],
    [{ prefix: "gw-ops00001", requests: 18420, error: 0, ttft_p95_ms: 243 }]);
  const heads = await screen.findAllByRole("columnheader");
  assert.ok(heads.length > 5);
  const off = heads.filter((head) => head.style.textAlign !== "center").map((head) => head.getAttribute("aria-label") ?? head.textContent ?? "");
  assert.deepEqual(off, [], `off-center headers: ${off.join(" | ")}`);
  for (const head of heads) {
    // The header is a flex row, so text-align alone would not move its label.
    const flex = head.firstElementChild as HTMLElement | null;
    if (flex) assert.equal(flex.style.justifyContent, "center", head.getAttribute("aria-label") ?? "");
  }
  const cell = (await screen.findByText("18,420")).closest("td")!;
  assert.equal(cell.style.textAlign, "center");
});

test("token table keeps other columns when the quality feed fails", async () => {
  const { user } = setup([{ name: "ops", prefix: "gw-ops00001", user_id: 7, created_at: "2026-10-01T00:00:00Z", ...all }], [], new Error("key-quality not deployed"));
  assert.ok(await screen.findByText("gw-ops00001"));
  await showTTFTColumn(user);
  assert.ok(screen.getByText(k.table.requests7d));
  assert.ok(screen.getByText(k.table.ttftP95));
  assert.ok(screen.getByText(k.table.errors7d));
  assert.ok(screen.getAllByText("—").length >= 3);
});
