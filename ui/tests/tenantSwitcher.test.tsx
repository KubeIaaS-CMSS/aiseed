import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";

const { i18n } = await createI18n(["tenant"], "en");
const { cleanup, render, screen } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { api } = await import("../src/api.ts");
const TenantSwitcher = (await import("../src/components/TenantSwitcher.tsx")).default;
const { TenantProvider } = await import("../src/components/tenantContext.tsx");

afterEach(() => cleanup());

test("tenant switcher announces the current tenant when it is not the first option", async () => {
  const original = api.tenants;
  api.tenants = async () => ({ active_tenant_id: 2, memberships: [
    { tenant_id: 1, slug: "a", name: "Tenant A", tenant_state: "active", role: "tenant_admin", status: "active", version: 1 },
    { tenant_id: 2, slug: "b", name: "Tenant B", tenant_state: "active", role: "tenant_viewer", status: "active", version: 1 },
  ] });
  try {
    render(<I18nextProvider i18n={i18n}><TenantProvider><TenantSwitcher /></TenantProvider></I18nextProvider>);
    const trigger = await screen.findByRole("button", { name: "Switch tenant" });
    assert.equal(trigger.textContent, "Tenant B");
    await userEvent.setup().click(trigger);
    assert.ok(await screen.findByRole("menuitemradio", { name: "Tenant B (tenant_viewer)", checked: true }));
    assert.ok(screen.getByRole("menuitemradio", { name: "Tenant A (tenant_admin)", checked: false }));
  } finally {
    api.tenants = original;
  }
});
