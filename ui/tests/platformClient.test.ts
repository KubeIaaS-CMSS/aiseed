import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import "./helpers/dom.ts";
import { tenantApi } from "../src/api/client/tenant.ts";
import { agentsApi } from "../src/api/client/agents.ts";

const originalFetch = globalThis.fetch;
afterEach(() => { globalThis.fetch = originalFetch; });

test("platform operations request a fresh proof for their exact target and reason", async () => {
  let issued = 0, calls = 0;
  globalThis.fetch = async (path, init) => {
    calls++;
    if (path === "/api/v1/platform/capabilities") {
      assert.deepEqual(JSON.parse(String(init?.body)), { action: "tenant.status.write", target_tenant_id: 7, reason: "capacity review" });
      assert.equal(init?.credentials, "include");
      return Response.json({ capability: "proof-" + ++issued }, { status: 201 });
    }
    assert.equal(path, "/api/v1/platform/tenants/7");
    assert.equal(init?.method, "PATCH");
    assert.equal(init?.credentials, "include");
    const headers = new Headers(init?.headers);
    assert.equal(headers.get("X-Aiseed-Platform-Capability"), "proof-" + issued);
    assert.equal(headers.get("X-Aiseed-Access-Reason"), "capacity review");
    assert.equal(headers.get("Content-Type"), "application/json");
    assert.deepEqual(JSON.parse(String(init?.body)), { status: "suspended" });
    return Response.json({ tenant_id: 7, status: "suspended" });
  };
  for (let i = 0; i < 2; i++) assert.deepEqual(await tenantApi.updatePlatformTenant(7, "suspended", "capacity review"), { tenant_id: 7, status: "suspended" });
  assert.equal(issued, 2);
  assert.equal(calls, 4);
});

test("denied capability stops before the platform operation", async () => {
  let calls = 0;
  globalThis.fetch = async (path) => {
    calls++; assert.equal(path, "/api/v1/platform/capabilities");
    return Response.json({ error: "access denied", code: "FORBIDDEN" }, { status: 403 });
  };
  await assert.rejects(tenantApi.platformTenants("review"));
  assert.equal(calls, 1);
});

test("catalog proof has no target tenant and is not put in its URL or body", async () => {
  let calls = 0;
  globalThis.fetch = async (path, init) => {
    if (++calls === 1) {
      assert.deepEqual(JSON.parse(String(init?.body)), { action: "tenant.catalog.read", target_tenant_id: 0, reason: "support request" });
      return Response.json({ capability: "catalog-proof" }, { status: 201 });
    }
    assert.equal(path, "/api/v1/platform/tenants");
    assert.equal(init?.body, undefined);
    assert.equal(init?.method, "GET");
    assert.equal(new Headers(init?.headers).get("X-Aiseed-Platform-Capability"), "catalog-proof");
    return Response.json({ items: [], total: 0 });
  };
  assert.deepEqual(await tenantApi.platformTenants("support request"), { items: [], total: 0 });
  assert.equal(calls, 2);
});

test("a failed platform operation is returned without an automatic retry", async () => {
  let calls = 0;
  globalThis.fetch = async () => ++calls === 1 ? Response.json({ capability: "one-proof" }, { status: 201 }) : Response.json({ error: "unavailable" }, { status: 503 });
  await assert.rejects(tenantApi.updatePlatformTenant(7, "suspended", "review"));
  assert.equal(calls, 2);
});

test("agent release uses a proof for the batch and node and accepts an empty response", async () => {
  let calls = 0;
  globalThis.fetch = async (path, init) => {
    calls++;
    if (path === "/api/v1/platform/capabilities") {
      assert.deepEqual(JSON.parse(String(init?.body)), {
        action: "agent_upgrade.release", target_upgrade_run_id: 7, target_node_uuid: "node-a", reason: "maintenance",
      });
      return Response.json({ capability: "release-proof" }, { status: 201 });
    }
    assert.equal(path, "/api/v1/agent-upgrades/7/items/node-a/release");
    assert.equal(init?.method, "POST");
    assert.equal(new Headers(init?.headers).get("X-Aiseed-Platform-Capability"), "release-proof");
    assert.deepEqual(JSON.parse(String(init?.body)), { note: "verified process shutdown" });
    return new Response(null, { status: 204 });
  };
  assert.equal(await agentsApi.releaseAgentUpgrade(7, "node-a", "verified process shutdown", "maintenance"), undefined);
  assert.equal(calls, 2);
});
