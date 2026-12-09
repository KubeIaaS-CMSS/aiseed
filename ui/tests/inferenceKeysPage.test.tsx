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
const { default: APIKeysPage } = await import("../src/pages/APIKeysPage.tsx");
const k = locale.apikeys;
type ExpiryPolicy = import("../src/api.ts").ApiKeyExpiryPolicy;
const expiryPolicy: ExpiryPolicy = { min_exclusive: "2000-01-01T00:00:00Z", max_inclusive: "2099-01-01T00:00:00Z" };
const original = { apiKeys: api.apiKeys, platformTokens: api.platformTokens, createApiKey: api.createApiKey, revokeApiKey: api.revokeApiKey, setApiKeyScope: api.setApiKeyScope, deployments: api.deployments };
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
function setup(items: import("../src/api.ts").ApiKey[] = [], qualityItems: import("../src/analyticsApi.ts").KeyQuality[] = [], qualityError?: Error, policy?: ExpiryPolicy) {
  api.apiKeys = async () => ({ items, total: items.length, expiry_policy: policy });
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
  render(<MemoryRouter><I18nextProvider i18n={i18n}><APIKeysPage /></I18nextProvider></MemoryRouter>);
  return { created, user: userEvent.setup(), setExpiryPolicy: (next?: ExpiryPolicy) => { policy = next; } };
}
afterEach(() => { cleanup(); Object.assign(api, original); analyticsApi.keyUsage = originalKeyUsage; analyticsApi.keyQuality = originalKeyQuality; });
after(() => closeChannels());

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
  const actions = { edit_scope: false, edit_priority: false, revoke: true };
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
  assert.equal(expired.queryByRole("button", { name: i18n.t("apikeys:scope.editAria", { name: "expired" }) }), null);
  assert.ok(within(screen.getByText("permanent").closest("tr")!).getByText(k.expiry.noExpiry));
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
  await user.click(within(row).getByRole("button", { name: i18n.t("apikeys:scope.editAria", { name: "scoped-app" }) }));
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
  assert.ok(await screen.findByText(k.scope.saved));
  assert.deepEqual(calls, [
    { prefix: "gw-scope0000", scope: { all_deployments: true, deployment_ids: [] } },
    { prefix: "gw-scope0000", scope: { all_deployments: true, deployment_ids: [] } },
  ]);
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

test("token table shows per-key requests, TTFT p95 and errors when the quality feed arrives", async () => {
  setup([
    { name: "ops", prefix: "gw-ops00001", user_id: 7, created_at: "2026-10-01T00:00:00Z", ...all },
    { name: "agent", prefix: "gw-agent001", user_id: 7, created_at: "2026-11-01T00:00:00Z", ...all },
    { name: "idle", prefix: "gw-idle0001", user_id: 7, created_at: "2026-11-20T00:00:00Z", ...all },
  ], [
    { prefix: "gw-ops00001", requests: 18420, error: 0, ttft_p95_ms: 243 },
    { prefix: "gw-agent001", requests: 6913, error: 27, ttft_p95_ms: 1180 },
  ]);
  assert.ok(await screen.findByText(k.table.requests7d));
  assert.ok(screen.getByText(k.table.ttftP95));
  assert.ok(screen.getByText(k.table.errors7d));
  assert.ok(screen.getByText("18,420"));
  assert.ok(screen.getByText("0.24 s"));
  assert.ok(screen.getByText("6,913"));
  assert.ok(screen.getByText("1.18 s"));
  assert.ok(screen.getByText("27"));
  // A key with no quality record shows dashes in the three new columns, not
  // a zero (the other dash comes from its empty today-token column).
  assert.ok(screen.getAllByText("—").length >= 3);
});

test("token table keeps other columns when the quality feed fails", async () => {
  setup([{ name: "ops", prefix: "gw-ops00001", user_id: 7, created_at: "2026-10-01T00:00:00Z", ...all }], [], new Error("key-quality not deployed"));
  assert.ok(await screen.findByText("gw-ops00001"));
  assert.ok(screen.getByText(k.table.requests7d));
  assert.ok(screen.getByText(k.table.ttftP95));
  assert.ok(screen.getByText(k.table.errors7d));
  assert.ok(screen.getAllByText("—").length >= 3);
});
