import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

const closeChannels = trackMessageChannels();
const { i18n, locale } = await createI18n(["apikeys"]);
const { cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const apiModule = await import("../src/api.ts");
const { APIError } = await import("../src/apiError.ts");
const { ConfigProvider } = await import("antd");
const { default: SecretModal } = await import("../src/pages/apikeys/SecretModal.tsx");
const { default: PlatformTokensCard } = await import("../src/pages/apikeys/PlatformTokensCard.tsx");
const k = locale.apikeys as Record<string, any>;
const p = k.platform as Record<string, any>;

type Token = import("../src/api.ts").PlatformToken;
const expiryPolicy = {
  min_exclusive: new Date(2030, 2, 10, 12).toISOString(),
  max_inclusive: new Date(2040, 2, 10).toISOString(),
};
const defaultDeadline = new Date(2030, 2, 11).toISOString();
const original = { platformTokens: apiModule.api.platformTokens, createPlatformToken: apiModule.api.createPlatformToken, deletePlatformToken: apiModule.api.deletePlatformToken, renewPlatformToken: apiModule.api.renewPlatformToken };
const token = (over: Partial<Token>): Token => ({ id: 1, name: "ci", prefix: "gwp_abcdefgh", scope: "read", created_at: "2026-10-11T08:00:00Z", expires_at: null, last_used_at: null, ...over });

function stub(list: () => Promise<Token[]>) {
  const created: unknown[] = [];
  const deleted: number[] = [];
  const renewed: Array<{ id: number; expiresAt: string; confirmExpired: boolean }> = [];
  let createError: Error | null = null;
  apiModule.api.platformTokens = async () => { const items = await list(); return { items, scopes: ["read", "reversible_write", "all_write"] as ("read" | "reversible_write" | "all_write")[], total: items.length, expiry_policy: expiryPolicy }; };
  apiModule.api.createPlatformToken = async (body) => {
    created.push(body);
    if (createError) throw createError;
    return { token: "gwp_FULLSECRETVALUE", item: token({ id: 9, name: body.name, scope: body.scope }) };
  };
  apiModule.api.deletePlatformToken = async (id) => { deleted.push(id); };
  apiModule.api.renewPlatformToken = async (id, expiresAt, confirmExpired) => { renewed.push({ id, expiresAt, confirmExpired }); };
  return { created, deleted, renewed, failCreateWith: (e: Error | null) => { createError = e; } };
}

function renderCard() {
  const user = userEvent.setup();
  render(<I18nextProvider i18n={i18n}><PlatformTokensCard /></I18nextProvider>);
  return user;
}

afterEach(() => {
  cleanup();
  Object.assign(apiModule.api, original);
});
after(() => closeChannels());

test("with no tokens the card says so and explains what a platform token is", async () => {
  stub(async () => []);
  renderCard();
  assert.ok(await screen.findByText(p.empty));
  assert.ok(screen.getByText(p.description));
  assert.ok(screen.getByText(/\/api\/v1\/nodes/));
});

test("tokens list their scope, use and expiry", async () => {
  stub(async () => [
    token({ id: 2, name: "ops", scope: "reversible_write", last_used_at: "2026-10-11T09:00:00Z", expires_at: "2027-01-01T00:00:00Z", remaining_seconds: 5460 }),
    token({ id: 3, name: "old-ci", expires_at: "2026-01-01T00:00:00Z", expired: true }),
    token({}),
  ]);
  renderCard();
  const ops = (await screen.findByText("ops")).closest("tr")!;
  assert.ok(within(ops).getByText(p.scopes.reversible_write));
  assert.ok(within(ops).getByText("1h 31m left"));
  assert.ok(within(screen.getByText("old-ci").closest("tr")!).getByText(k.status.expired));
  const ci = screen.getByText("ci").closest("tr")!;
  assert.ok(within(ci).getByText(p.scopes.read));
  assert.ok(within(ci).getByText(k.never));
  assert.ok(within(ci).getByText(p.noExpiry));
  assert.ok(within(ci).getByText("gwp_abcdefgh"));
});

test("finite platform tokens can be renewed and never-expiring tokens cannot", async () => {
  const items = [
    token({ id: 7, name: "renew-me", expires_at: "2027-01-01T00:00:00Z", renew_expiry: { ...expiryPolicy, requires_confirmation: false } }),
    token({ id: 8, name: "forever", expires_at: null }),
  ];
  const api = stub(async () => items);
  const user = renderCard();
  const row = (await screen.findByText("renew-me")).closest("tr")!;
  assert.ok(within(row).getByRole("button", { name: k.renew.extend }));
  assert.equal(within(screen.getByText("forever").closest("tr")!).queryByRole("button", { name: k.renew.extend }), null);
  await user.click(within(row).getByRole("button", { name: k.renew.extend }));
  const dialog = await screen.findByRole("dialog");
  await user.click(within(dialog).getByRole("button", { name: k.renew.extend }));
  await waitFor(() => assert.equal(api.renewed.length, 1));
  assert.deepEqual(api.renewed[0], { id: 7, expiresAt: defaultDeadline, confirmExpired: false });
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
});

test("renewing an expired platform token requires confirmation", async () => {
  const api = stub(async () => [token({ id: 9, name: "expired", expires_at: "2026-01-01T00:00:00Z", expired: true, renew_expiry: { ...expiryPolicy, requires_confirmation: true } })]);
  const user = renderCard();
  const row = (await screen.findByText("expired")).closest("tr")!;
  await user.click(within(row).getByRole("button", { name: k.renew.restore }));
  const dialog = await screen.findByRole("dialog");
  const submit = within(dialog).getByRole("button", { name: k.renew.restore }) as HTMLButtonElement;
  assert.equal(submit.disabled, true);
  await user.click(within(dialog).getByRole("checkbox", { name: k.renew.confirm }));
  assert.equal(submit.disabled, false);
  await user.click(submit);
  await waitFor(() => assert.deepEqual(api.renewed, [{ id: 9, expiresAt: defaultDeadline, confirmExpired: true }]));
});

test("renewal keeps errors visible and resubmits the chosen calendar date from the keyboard", async () => {
  let reads = 0;
  const row = token({ id: 7, expires_at: expiryPolicy.min_exclusive, renew_expiry: { ...expiryPolicy, requires_confirmation: false } });
  stub(async () => { reads++; return [row]; });
  let calls = 0;
  apiModule.api.renewPlatformToken = async (id, expiresAt, confirmExpired) => {
    calls++;
    assert.equal(id, 7);
    assert.equal(confirmExpired, false);
    assert.equal(expiresAt, new Date(2030, 3, 11).toISOString());
    if (calls === 1) throw new APIError("PLATFORM_TOKEN_EXPIRY_INVALID", undefined, "invalid", 400);
    row.expires_at = expiresAt;
  };
  const user = renderCard();
  await user.click(await screen.findByRole("button", { name: k.renew.extend }));
  const dialog = within(await screen.findByRole("dialog"));
  const input = dialog.getByLabelText(k.expiry.date);
  fireEvent.change(input, { target: { value: "" } });
  await user.click(dialog.getByRole("button", { name: k.renew.extend }));
  assert.ok(await dialog.findByText(k.expiry.required));
  assert.equal(calls, 0);
  fireEvent.change(input, { target: { value: "2030-04-10" } });
  await user.click(dialog.getByRole("button", { name: k.renew.extend }));
  assert.ok(await dialog.findByText(i18n.t("common:apiError.PLATFORM_TOKEN_EXPIRY_INVALID")));
  assert.equal((input as HTMLInputElement).value, "2030-04-10");
  const before = reads;
  dialog.getByRole("button", { name: k.renew.extend }).focus();
  await user.keyboard("{Enter}");
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
  assert.equal(calls, 2);
  assert.ok(reads > before);
});

for (const outcome of ["committed", "offline", "stale"] as const) {
  test(`renewal reconciles ${outcome} response without changing the credential`, async () => {
    let submitted = false;
    const row = token({ id: 7, expires_at: expiryPolicy.min_exclusive, renew_expiry: { ...expiryPolicy, requires_confirmation: false } });
    stub(async () => {
      if (submitted && outcome === "offline") throw new Error("offline");
      return [row];
    });
    apiModule.api.renewPlatformToken = async (_id, deadline) => {
      submitted = true;
      if (outcome === "committed") row.expires_at = deadline;
      if (outcome === "stale") throw new APIError("PLATFORM_TOKEN_EXPIRY_STATE", undefined, "state changed", 409);
      throw new Error("response lost");
    };
    const user = renderCard();
    await user.click(await screen.findByRole("button", { name: k.renew.extend }));
    const dialog = within(await screen.findByRole("dialog"));
    await user.click(dialog.getByRole("button", { name: k.renew.extend }));
    if (outcome === "committed") {
      await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
    } else if (outcome === "offline") {
      assert.ok(await dialog.findByText(k.renew.unconfirmed));
    } else {
      assert.ok(await dialog.findByText(i18n.t("common:apiError.PLATFORM_TOKEN_EXPIRY_STATE")));
      assert.equal((dialog.getByRole("button", { name: k.renew.extend }) as HTMLButtonElement).disabled, true);
    }
  });
}

test("renewal stays open and submits once while pending", async () => {
  stub(async () => [token({ renew_expiry: { ...expiryPolicy, requires_confirmation: false } })]);
  let calls = 0;
  let release!: () => void;
  const pending = new Promise<void>((resolve) => { release = resolve; });
  apiModule.api.renewPlatformToken = async () => { calls++; await pending; };
  const user = renderCard();
  await user.click(await screen.findByRole("button", { name: k.renew.extend }));
  const dialog = await screen.findByRole("dialog");
  fireEvent.submit(dialog.querySelector("form")!);
  fireEvent.submit(dialog.querySelector("form")!);
  await user.keyboard("{Escape}");
  assert.equal(calls, 1);
  assert.ok(screen.getByRole("dialog"));
  release();
  await waitFor(() => assert.equal(screen.queryAllByRole("dialog").length, 0));
});

test("a new token defaults to read and is shown once", async () => {
  const api = stub(async () => []);
  const user = renderCard();
  await screen.findByText(p.empty);
  await user.click(screen.getByRole("button", { name: p.create }));
  const dialog = await screen.findByRole("dialog");
  await user.type(within(dialog).getByRole("textbox"), "claude-code");
  assert.equal((within(dialog).getByRole("radio", { name: p.scopes.read }) as HTMLInputElement).checked, true);
  const modes = within(within(dialog).getByRole("radiogroup", { name: k.expiry.label })).getAllByRole("radio");
  assert.deepEqual(modes.map((mode) => mode.getAttribute("aria-label")), [k.expiry.onDate, k.expiry.noExpiry]);
  assert.equal(modes[0].getAttribute("aria-checked"), "true");
  assert.equal((within(dialog).getByLabelText(k.expiry.date) as HTMLInputElement).value, "2030-03-10");
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  await waitFor(() => assert.deepEqual(api.created, [{ name: "claude-code", scope: "read", expires_at: defaultDeadline }]));
  assert.ok(await screen.findByText("gwp_FULLSECRETVALUE"));
  assert.ok(screen.getByText(k.secret.warning));
});

test("a write token with a lifetime", async () => {
  const api = stub(async () => []);
  const user = renderCard();
  await screen.findByText(p.empty);
  await user.click(screen.getByRole("button", { name: p.create }));
  const dialog = await screen.findByRole("dialog");
  await user.type(within(dialog).getByRole("textbox"), "ops");
  await user.click(within(dialog).getByRole("radio", { name: p.scopes.reversible_write }));
  fireEvent.change(within(dialog).getByLabelText(k.expiry.date), { target: { value: "2030-04-10" } });
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  await waitFor(() => assert.deepEqual(api.created, [{ name: "ops", scope: "reversible_write", expires_at: new Date(2030, 3, 11).toISOString() }]));
});

test("the dialog submits from the keyboard", async () => {
  const api = stub(async () => []);
  const user = renderCard();
  await screen.findByText(p.empty);
  await user.click(screen.getByRole("button", { name: p.create }));
  const dialog = await screen.findByRole("dialog");
  await user.type(within(dialog).getByRole("textbox"), "kb");
  within(dialog).getByRole("radio", { name: p.scopes.reversible_write }).focus();
  await user.keyboard(" ");
  assert.equal((within(dialog).getByRole("radio", { name: p.scopes.reversible_write }) as HTMLInputElement).checked, true);
  within(dialog).getByRole("radio", { name: k.expiry.onDate }).focus();
  await user.keyboard("{ArrowRight}");
  assert.equal(within(dialog).queryByLabelText(k.expiry.date), null);
  within(dialog).getByRole("textbox").focus();
  await user.keyboard("{Enter}");
  await waitFor(() => assert.deepEqual(api.created, [{ name: "kb", scope: "reversible_write", expires_at: undefined }]));
});

test("a refused create says why and keeps the dialog", async () => {
  const api = stub(async () => []);
  api.failCreateWith(new APIError("PLATFORM_TOKEN_NOT_ALLOWED", undefined, "platform tokens are managed from a login session", 403));
  const user = renderCard();
  await screen.findByText(p.empty);
  await user.click(screen.getByRole("button", { name: p.create }));
  const dialog = await screen.findByRole("dialog");
  await user.type(within(dialog).getByRole("textbox"), "x");
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  assert.ok(await screen.findByText(i18n.t("common:apiError.PLATFORM_TOKEN_NOT_ALLOWED")));
  assert.ok(screen.getByRole("dialog"));
  assert.equal((within(dialog).getByRole("textbox") as HTMLInputElement).value, "x");
  api.failCreateWith(null);
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  assert.ok(await screen.findByText("gwp_FULLSECRETVALUE"));
  assert.equal(api.created.length, 2);
});

test("revoking asks first, then removes the token", async () => {
  let items = [token({ id: 5, name: "old" })];
  const api = stub(async () => items);
  const user = renderCard();
  const row = (await screen.findByText("old")).closest("tr")!;
  await user.click(within(row).getByRole("button", { name: p.revoke }));
  assert.ok(await screen.findByText(i18n.t("apikeys:platform.revokeConfirm", { name: "old" })));
  assert.match(i18n.t("apikeys:platform.revokeConfirm", { name: "old" }), /old/);
  items = [];
  await user.click(screen.getAllByRole("button", { name: p.revoke }).at(-1)!);
  await waitFor(() => assert.deepEqual(api.deleted, [5]));
  assert.ok(await screen.findByText(p.empty));
});

test("a failed list is shown as an error", async () => {
  stub(async () => { throw new Error("tokens offline"); });
  renderCard();
  assert.ok(await screen.findByText(/tokens offline/));
});


test("empty and whitespace names stay in the form without issuing a mutation", async () => {
  const api = stub(async () => []);
  const user = renderCard();
  await user.click(screen.getByRole("button", { name: p.create }));
  const dialog = await screen.findByRole("dialog");
  for (const name of ["", "   "]) {
    const input = within(dialog).getByRole("textbox");
    await user.clear(input);
    if (name) await user.type(input, name);
    await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
    assert.ok(await within(dialog).findByText(k.create.nameRequired));
    assert.equal(api.created.length, 0);
  }
});

test("Chinese names use the trimmed UTF-8 byte limit, not character count", async () => {
  const api = stub(async () => []);
  const { i18n: zh, locale: zhLocale } = await createI18n(["apikeys"], "zh");
  const labels = zhLocale.apikeys;
  const user = userEvent.setup();
  render(<I18nextProvider i18n={zh}><PlatformTokensCard /></I18nextProvider>);
  await user.click(screen.getByRole("button", { name: labels.platform.create }));
  const dialog = await screen.findByRole("dialog");
  const input = within(dialog).getByRole("textbox");
  await user.type(input, "中".repeat(43));
  await user.click(within(dialog).getByRole("button", { name: /^创\s*建$/ }));
  assert.ok(await within(dialog).findByText("名称不能超过 128 个 UTF-8 字节（中文通常占 3 个字节）"));
  assert.equal(api.created.length, 0);
  await user.clear(input);
  const boundary = "中".repeat(42) + "ab";
  await user.type(input, `  ${boundary}  `);
  await user.click(within(dialog).getByRole("button", { name: /^创\s*建$/ }));
  await waitFor(() => assert.deepEqual(api.created, [{ name: boundary, scope: "read", expires_at: defaultDeadline }]));
});

test("the one-time secret surface inherits theme colors and spacing", async () => {
  render(<I18nextProvider i18n={i18n}><ConfigProvider theme={{ token: { colorFillTertiary: "#123456", paddingSM: 19, borderRadius: 7, marginSM: 17, fontFamilyCode: "Courier" } }}>
    <SecretModal secret="gwp_THEME_CHECK" onClose={() => {}} />
  </ConfigProvider></I18nextProvider>);
  const secret = await screen.findByText("gwp_THEME_CHECK");
  const style = getComputedStyle(secret);
  assert.equal(style.backgroundColor, "rgb(18, 52, 86)");
  assert.equal(style.padding, "19px");
  assert.equal(style.borderRadius, "7px");
  assert.equal(style.fontFamily, "Courier");
  assert.ok(screen.getByRole("button", { name: "Copy API token" }));
});


test("repeated Enter while creation is in flight issues one mutation", async () => {
  stub(async () => []);
  let calls = 0;
  let release!: () => void;
  const pending = new Promise<void>((resolve) => { release = resolve; });
  apiModule.api.createPlatformToken = async (body) => {
    calls++;
    await pending;
    return { token: "gwp_ONCE", item: token({ name: body.name }) };
  };
  const user = renderCard();
  await user.click(screen.getByRole("button", { name: p.create }));
  const dialog = await screen.findByRole("dialog");
  const input = within(dialog).getByRole("textbox");
  await user.type(input, "once");
  fireEvent.keyDown(input, { key: "Enter", code: "Enter", keyCode: 13 });
  fireEvent.keyDown(input, { key: "Enter", code: "Enter", keyCode: 13 });
  await waitFor(() => assert.equal(calls, 1));
  await user.keyboard("{Enter}{Enter}");
  assert.equal(calls, 1);
  release();
  assert.ok(await screen.findByText("gwp_ONCE"));
});


for (const secret of ["gwp_CLOSED_PLATFORM_SECRET", "gw-CLOSED_INFERENCE_SECRET"]) {
  test(`closing the shared one-time modal removes ${secret.startsWith("gwp_") ? "platform" : "inference"} secret from hidden DOM`, async () => {
    function Owner() {
      const [value, setValue] = React.useState<string | null>(secret);
      return <SecretModal secret={value} onClose={() => setValue(null)} />;
    }
    const user = userEvent.setup();
    render(<I18nextProvider i18n={i18n}><ConfigProvider theme={{ token: { motion: false } }}><Owner /></ConfigProvider></I18nextProvider>);
    assert.ok(await screen.findByText(secret));
    await user.click(screen.getByRole("button", { name: k.secret.saved }));
    await waitFor(() => assert.equal(document.body.textContent?.includes(secret), false));
    assert.equal(document.body.innerHTML.includes(secret), false);
  });
}
