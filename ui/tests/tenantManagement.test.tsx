import assert from "node:assert/strict";
import { afterEach, beforeEach, mock, test } from "node:test";
import React from "react";
import { MemoryRouter } from "react-router-dom";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
const { i18n } = await createI18n(["tenant"], "en");
const { render, screen, cleanup, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { api } = await import("../src/api.ts");
const Page = (await import("../src/pages/TenantManagementPage.tsx")).default;
const { TenantProvider } = await import("../src/components/tenantContext.tsx");
const originalFormData = globalThis.FormData;
let scope = { tenant_id: 1, members: false, create_local_accounts: false, manage_invitations: false, accept_invitations: false, quotas: false, grants: false, audit: true, platform: false, roles: ["tenant_viewer", "tenant_operator", "tenant_admin"], member_statuses: ["active", "suspended", "locked"], platform_statuses: ["active", "suspended"] };
beforeEach(() => {
  globalThis.FormData = dom.window.FormData as typeof FormData;
  scope = { ...scope, members: false, create_local_accounts: false, manage_invitations: false, accept_invitations: false, quotas: false, grants: false, audit: true, platform: false };
  mock.method(api, "tenants", async () => ({ memberships: [], active_tenant_id: 1 }));
  mock.method(api, "tenantManagement", async () => scope);
  mock.method(api, "tenantMembers", async () => ({ items: [], total: 0 }));
  mock.method(api, "tenantQuotas", async () => ({ items: [], total: 0 }));
  mock.method(api, "tenantGrants", async () => ({ items: [], total: 0 }));
  mock.method(api, "tenantAudit", async () => ({ items: [], total: 0 }));
  mock.method(api, "platformTenants", async () => ({ items: [], total: 0 }));
});
afterEach(() => { cleanup(); mock.restoreAll(); globalThis.FormData = originalFormData; });
function mount() { return render(<MemoryRouter><I18nextProvider i18n={i18n}><TenantProvider><Page /></TenantProvider></I18nextProvider></MemoryRouter>); }

test("viewer requests audit only and has no administration controls", async () => {
  const members = mock.method(api, "tenantMembers", async () => { throw Error("unexpected members request"); });
  const quotas = mock.method(api, "tenantQuotas", async () => { throw Error("unexpected quotas request"); });
  const grants = mock.method(api, "tenantGrants", async () => { throw Error("unexpected grants request"); });
  const platform = mock.method(api, "platformTenants", async () => { throw Error("unexpected platform request"); });
  mount(); await screen.findByRole("heading", { name: "Audit events" });
  assert.equal(members.mock.callCount() + quotas.mock.callCount() + grants.mock.callCount() + platform.mock.callCount(), 0);
  assert.equal(screen.queryByRole("button", { name: "Create invitation" }), null);
  assert.equal(screen.queryByRole("button", { name: "Create local account" }), null);
  assert.equal(screen.queryByRole("alert"), null);
  assert.ok(screen.getByText("No records."));
});

test("local account form uses the server-authorized create action", async () => {
  scope.members = true;
  scope.create_local_accounts = true;
  const save = mock.method(api, "createTenantLocalAccount", async () => ({ user_id: 5, username: "analyst", role: "tenant_operator", status: "active", version: 1, created_at: "" }));
  mount(); const form = within(await screen.findByRole("form", { name: "Create local account" }));
  const user = userEvent.setup();
  await user.type(form.getByRole("textbox", { name: "Username" }), "analyst");
  await user.type(form.getByLabelText("Initial password"), "cloud glass northern field");
  await user.selectOptions(form.getByRole("combobox", { name: "Role" }), "tenant_operator");
  await user.click(form.getByRole("button", { name: "Create local account" }));
  await screen.findByText("Saved.");
  assert.deepEqual(save.mock.calls[0].arguments, ["analyst", "cloud glass northern field", "tenant_operator"]);
});

test("loading and failed permission reads can be retried", async () => {
  mock.method(api, "tenantManagement", async () => { throw Error("permission service unavailable"); });
  mount(); assert.ok(screen.getByRole("status"));
  assert.match((await screen.findByRole("alert")).textContent ?? "", /permission service unavailable/);
  mock.method(api, "tenantManagement", async () => scope);
  await userEvent.setup().click(screen.getByRole("button", { name: "Refresh" }));
  await screen.findByRole("heading", { name: "Audit events" });
  assert.equal(screen.queryByRole("alert"), null);
});

test("an administrator issues an invitation by account ID and revokes it after readback", async () => {
  scope.manage_invitations = true;
  scope.accept_invitations = true;
  const invitation = { id: 7, tenant_id: 1, recipient_user_id: 42, role: "tenant_viewer", expires_at: "2026-12-28T11:00:00Z" };
  const issue = mock.method(api, "issueTenantInvitation", async () => ({ ...invitation, code: "private-invitation" }));
  let revoked = false;
  mock.method(api, "tenantInvitations", async () => ({ items: revoked ? [] : [invitation] }));
  const revoke = mock.method(api, "revokeTenantInvitation", async () => { revoked = true; });
  mount();
  const input = await screen.findByRole("spinbutton", { name: "Recipient account ID" });
  const user = userEvent.setup();
  await user.type(input, "42{Enter}");
  assert.equal((await screen.findByLabelText("New invitation code") as HTMLInputElement).value, "private-invitation");
  assert.deepEqual(issue.mock.calls[0].arguments.slice(0, 2), [42, "tenant_viewer"]);
  assert.equal((input as HTMLInputElement).value, "");
  await user.click(await screen.findByRole("button", { name: "Revoke invitation 7" }));
  await screen.findByText("No pending invitations.");
  assert.equal(revoke.mock.calls[0].arguments[0], 7);
  assert.equal(screen.queryByLabelText("New invitation code"), null);
});

test("an invite recipient can accept and refresh tenant choices without administrator controls", async () => {
  scope.accept_invitations = true;
  const tenant = { tenant_id: 2, slug: "research", name: "Research", tenant_state: "active", role: "tenant_viewer", status: "active", version: 1 };
  const accept = mock.method(api, "acceptTenantInvitation", async () => tenant);
  const list = mock.method(api, "tenants", async () => ({ memberships: [], active_tenant_id: 1 }));
  mount();
  const user = userEvent.setup();
  await user.type(await screen.findByLabelText("Invitation code"), "private-invitation");
  await user.click(screen.getByRole("button", { name: "Accept invitation" }));
  await screen.findByText("You joined Research. Use the tenant switcher to enter it.");
  await waitFor(() => assert.equal(list.mock.callCount(), 2));
  assert.equal(accept.mock.calls[0].arguments[0], "private-invitation");
  assert.equal(screen.queryByRole("button", { name: "Create invitation" }), null);
});

test("quota edits require explicit save and preserve usage evidence", async () => {
  scope.quotas = true;
  mock.method(api, "tenantQuotas", async () => ({ items: [{ dimension: "instances", limit: 4, reserved: 2, running: 1 }], total: 1 }));
  const save = mock.method(api, "setTenantQuota", async () => ({ dimension: "instances", limit: 6, reserved: 2, running: 1 }));
  mount(); const input = await screen.findByRole("spinbutton", { name: "Limit instances" });
  const user = userEvent.setup(); await user.clear(input); await user.type(input, "6"); await user.tab();
  assert.equal(save.mock.callCount(), 0);
  await user.click(screen.getByRole("button", { name: "Save quota" }));
  await waitFor(() => assert.equal(save.mock.callCount(), 1));
  assert.deepEqual(save.mock.calls[0].arguments, ["instances", 6]);
});

test("grant editor offers only server-authorized narrowing actions", async () => {
  scope.grants = true;
  mock.method(api, "tenantGrants", async () => ({ total: 1, items: [{ id: 2, tenant_id: 1, resource_type: "node", resource_id: 42, actions: { read: true, use: true, manage: false, terminal: false }, allowed_actions: ["read", "use"], status: "active", valid_from: "", created_by: 1, version: 1, created_at: "", updated_at: "" }] }));
  const save = mock.method(api, "putTenantGrant", async () => ({}));
  mount(); const form = await screen.findByRole("form", { name: "Actions node 42" });
  assert.equal(within(form).queryByRole("checkbox", { name: "Manage" }), null);
  assert.equal(within(form).queryByRole("checkbox", { name: "Terminal" }), null);
  const user = userEvent.setup(); await user.click(within(form).getByRole("checkbox", { name: "Use" }));
  await user.click(within(form).getByRole("button", { name: "Save grant" }));
  await waitFor(() => assert.equal(save.mock.callCount(), 1));
  assert.deepEqual(save.mock.calls[0].arguments, ["node", 42, ["read"]]);
});

test("platform catalog is loaded only after an explicit access reason", async () => {
  scope.platform = true;
  const catalog = mock.method(api, "platformTenants", async () => ({ total: 1, items: [{ id: 2, name: "Tenant B", slug: "b", status: "active", created_at: "", updated_at: "" }] }));
  mount(); const input = await screen.findByRole("textbox", { name: "Access reason" });
  assert.equal(catalog.mock.callCount(), 0);
  const user = userEvent.setup(); await user.type(input, "capacity review{Enter}");
  await screen.findByText("Tenant B");
  assert.deepEqual(catalog.mock.calls[0].arguments, ["capacity review"]);
});

test("platform account editor loads the selected login namespace and saves through explicit account access", async () => {
  scope.platform = true;
  mock.method(api, "platformTenants", async () => ({ total: 1, items: [{ id: 2, name: "Tenant B", slug: "b", status: "active", created_at: "", updated_at: "" }] }));
  let status = "active";
  const list = mock.method(api, "platformLocalAccounts", async () => ({ items: [{ user_id: 31, username: "analyst", status }], statuses: ["active", "locked"] }));
  const save = mock.method(api, "updatePlatformLocalAccount", async (_tenantID: number, _userID: number, next: string) => { status = next; });
  mount();
  const user = userEvent.setup();
  await user.type(await screen.findByRole("textbox", { name: "Access reason" }), "account review{Enter}");
  await user.click(await screen.findByRole("button", { name: "Local accounts in Tenant B" }));
  const panel = within(screen.getByRole("region", { name: "Local accounts in Tenant B" }));
  assert.equal(list.mock.callCount(), 0);
  await user.click(panel.getByRole("button", { name: "Load local accounts" }));
  const statusControl = await panel.findByRole("combobox", { name: "Account status for analyst" });
  assert.equal(panel.queryByRole("option", { name: "Suspended" }), null);
  await user.selectOptions(statusControl, "locked");
  assert.equal(save.mock.callCount(), 0);
  await user.click(panel.getByRole("button", { name: "Save status" }));
  await panel.findByText("Saved.");
  assert.deepEqual(save.mock.calls[0].arguments, [2, 31, "locked", "account review"]);
  assert.deepEqual(list.mock.calls.map(call => call.arguments), [[2, "account review", undefined], [2, "account review", undefined]]);
  assert.equal((panel.getByRole("combobox", { name: "Account status for analyst" }) as HTMLSelectElement).value, "locked");
  await user.clear(screen.getByRole("textbox", { name: "Access reason" }));
  assert.equal(screen.queryByRole("region", { name: "Local accounts in Tenant B" }), null);
});
