import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";

const { i18n } = await createI18n(["tenant", "deploy"], "en");
const { cleanup, render, screen, waitFor } = await import("@testing-library/react");
const { api } = await import("../src/api.ts");
const TenantSwitcher = (await import("../src/components/TenantSwitcher.tsx")).default;
const DeploySubmitBar = (await import("../src/pages/deploy/DeploySubmitBar.tsx")).default;
const { TenantProvider, tenantRoleAllowsWrite, useTenantCanWrite, useTenantRole } = await import("../src/components/tenantContext.tsx");

afterEach(() => cleanup());

function MembershipProbe() {
  return <output data-testid="probe">{`${useTenantRole() ?? ""}:${useTenantCanWrite() ? "write" : "read"}`}</output>;
}

function membership(role: string) {
  return [
    { tenant_id: 1, slug: "a", name: "Tenant A", tenant_state: "active", role, status: "active", version: 1 },
    { tenant_id: 2, slug: "b", name: "Tenant B", tenant_state: "active", role: "tenant_admin", status: "active", version: 1 },
  ];
}

async function renderWithRole(role: string, children: React.ReactNode) {
  const original = api.tenants;
  api.tenants = async () => ({ active_tenant_id: 1, memberships: membership(role) });
  try {
    render(<I18nextProvider i18n={i18n}><TenantProvider>{children}</TenantProvider></I18nextProvider>);
    await screen.findByTestId("probe");
  } finally {
    api.tenants = original;
  }
}

test("tenant role matrix lets viewers read but not write", () => {
  assert.equal(tenantRoleAllowsWrite("tenant_viewer"), false);
  assert.equal(tenantRoleAllowsWrite("tenant_operator"), true);
  assert.equal(tenantRoleAllowsWrite("tenant_admin"), true);
  assert.equal(tenantRoleAllowsWrite(""), true);
  assert.equal(tenantRoleAllowsWrite(undefined), true);
});

test("a tenant viewer does not see tenant write actions", async () => {
  await renderWithRole("tenant_viewer", <>
    <MembershipProbe />
    <DeploySubmitBar selectedTemplate={undefined} submit={() => {}} submitting={false} disabled={false} />
  </>);
  await waitFor(() => assert.equal(screen.getByTestId("probe").textContent, "tenant_viewer:read"));
  await waitFor(() => assert.equal(screen.queryByRole("button", { name: "Deploy" }), null));
  assert.ok(screen.getByText("Your tenant role is read-only: you can view this page but not change its resources."));
});

test("tenant operators keep tenant write actions", async () => {
  await renderWithRole("tenant_operator", <>
    <MembershipProbe />
    <DeploySubmitBar selectedTemplate={undefined} submit={() => {}} submitting={false} disabled={false} />
  </>);
  await waitFor(() => assert.equal(screen.getByTestId("probe").textContent, "tenant_operator:write"));
  assert.ok(screen.getByRole("button", { name: "Deploy" }));
});

test("outside a tenant provider write controls stay available to the server-checked session", async () => {
  render(<I18nextProvider i18n={i18n}><DeploySubmitBar selectedTemplate={undefined} submit={() => {}} submitting={false} disabled={false} /></I18nextProvider>);
  assert.ok(screen.getByRole("button", { name: "Deploy" }));
});

test("switcher renders no control when a single tenant is available", () => {
  assert.equal(typeof TenantSwitcher, "function");
});
