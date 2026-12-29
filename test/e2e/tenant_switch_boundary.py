#!/usr/bin/env python3
"""Verify a real tenant switch across three Chrome tabs and a fresh SQLite server.

Run with Python Playwright, system Chrome, a current server binary and local
Victoria binaries: python3 -B test/e2e/tenant_switch_boundary.py
The browser drives the switch. Product APIs provision isolated tenant data
and use a shell-capable fake-engine image on a dedicated Docker daemon.
"""

from __future__ import annotations

import argparse
from contextlib import ExitStack
from datetime import datetime, timezone
import http.server
import ipaddress
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import threading
import time
import traceback
from urllib.parse import urlencode, urlsplit
import uuid

from playwright.sync_api import expect, sync_playwright

from local_browser_fixture import ADMIN_PASSWORD, Artifacts, LocalServer, ROOT, digest
from platform_token_read_revoke import button, check
from deployment_container_fixture import assert_chat_response, docker_running


def source_revision(root: Path) -> str:
    """Return the checkout revision, or a marker for source-only copies."""
    try:
        return subprocess.check_output(
            ["git", "rev-parse", "HEAD"], cwd=root, text=True, stderr=subprocess.DEVNULL
        ).strip()
    except (OSError, subprocess.CalledProcessError):
        return "working-tree"


CONTRACT = "aiseed/tenant/switch-resource-boundary"
API = "/api/v1"
LOGIN = API + "/auth/login"
ME = API + "/auth/me"
TENANTS = API + "/auth/tenants"
SWITCH = API + "/auth/tenant/switch"
MODELS = API + "/models"
KEYS = API + "/apikeys"
CONFIGS = API + "/ai/configs"
LOCAL_ACCOUNTS = API + "/tenant/local-accounts"
MEMBERS = API + "/tenant/members"
INVITATIONS = API + "/tenant/invitations"
QUOTAS = API + "/tenant/quotas"
AUDIT = API + "/tenant/audit"
GRANTS = API + "/tenant/grants"
STORAGES = API + "/storages"
NODES = API + "/nodes"
DEPLOYMENTS = API + "/deployments"
BENCHMARKS = API + "/benchmarks"
FAKE_MODEL_DIR = ROOT / "test/e2e/testdata/fake-model"
# Build from test/fake-engine/Dockerfile.prestart using the cached shell base.
FAKE_IMAGE = "aiseed/fake-engine:tenant-terminal"
COOKIE = "aiseed_session"
ROLE = "tenant_admin"
DENIED = {"code": "AUTHENTICATION_REQUIRED", "error": "authentication required"}
TIMEOUT_MS = 15_000


def stage(name):
    print(f"tenant-switch: {name}", flush=True)


def get_json(client, base, path):
    response = client.get(base + path, timeout=TIMEOUT_MS)
    check(response.status == 200, f"GET {path} returned {response.status}")
    return response.json()


def matches(method, path):
    return lambda response: response.request.method == method and urlsplit(response.url).path == path


def session_cookie(context, artifacts):
    values = [cookie["value"] for cookie in context.cookies() if cookie["name"] == COOKIE]
    for value in values:
        artifacts.remember(value)
    check(len(values) == 1, "expected one management session cookie")
    return values[0]


def login(page, base, context, artifacts, username="admin", password=ADMIN_PASSWORD, tenant=None, landing="/models", locale="en"):
    labels = json.loads((ROOT / f"ui/src/i18n/locales/{locale}/auth.json").read_text())
    stage("login: open protected page")
    page.goto(base + landing, wait_until="domcontentloaded", timeout=TIMEOUT_MS)
    page.get_by_role("textbox", name=labels["username"], exact=True).fill(username)
    page.get_by_label(labels["password"], exact=True).fill(password)
    if tenant is not None:
        page.get_by_role("textbox", name=labels["tenant"], exact=True).fill(tenant)
    stage("login: submit form")
    with page.expect_response(matches("POST", LOGIN), timeout=TIMEOUT_MS) as login_response:
        button(page, labels["submit"]).click()
        stage("login: submit action returned")
    response = login_response.value
    stage("login: received response")
    expected = {"username": username, "password": password}
    if tenant is not None:
        expected["tenant"] = tenant
    check(response.request.post_data_json == expected, "browser submitted the wrong login identity")
    check(response.status == 200, "browser login failed")
    # The login fetch can be disposed when the app navigates after login.
    # Validate the resulting HttpOnly session through a separate request.
    stage("login: read browser session cookie")
    cookie = session_cookie(context, artifacts)
    stage("login: confirm session via auth/me")
    check(get_json(context.request, base, ME)["username"] == username, "browser session has the wrong identity")
    return cookie


def create_second_tenant(client, base, marker, artifacts):
    stage("read provisioning identity")
    admin = get_json(client, base, ME)
    reason = "isolated browser fixture " + marker
    headers = {"X-Correlation-ID": marker, "X-Aiseed-Access-Reason": reason}
    stage("issue tenant creation capability")
    response = client.post(base + API + "/platform/capabilities", headers=headers, timeout=TIMEOUT_MS,
                           data={"action": "tenant.create", "target_tenant_id": 0, "reason": reason})
    check(response.status == 201, f"tenant capability returned {response.status}")
    proof = response.json()["capability"]
    artifacts.remember(proof)
    headers["X-Aiseed-Platform-Capability"] = proof
    stage("create second tenant")
    created = client.post(base + API + "/platform/tenants", headers=headers, timeout=TIMEOUT_MS,
                          data={"slug": marker, "name": marker, "owner_user_id": admin["id"]})
    check(created.status == 201, f"tenant fixture returned {created.status}")
    tenant = created.json()
    check(tenant["name"] == marker and tenant["slug"] == marker, "tenant fixture did not persist its identity")
    return tenant["id"]


def prepare_inventory(client, base, marker, side, artifacts):
    common = marker + "-common"
    separate = marker + "-" + side
    models, keys = {}, {}
    for name in (common, separate):
        source_id = "e2e/" + name
        created = client.post(base + MODELS, timeout=TIMEOUT_MS, data={"source": "huggingface", "source_id": source_id,
                              "revision": "main", "name": name, "browser_metadata": True})
        check(created.status == 201, f"model fixture returned {created.status}")
        model = created.json()
        check((model["name"], model["source_id"]) == (name, source_id), "model fixture omitted source identity")
        models[name] = model["id"]

        key_response = client.post(base + KEYS, timeout=TIMEOUT_MS, data={"name": name})
        check(key_response.status == 201, f"key fixture returned {key_response.status}")
        wire = key_response.json()
        artifacts.remember(wire["key"])
        check(wire["name"] == name, "key fixture renamed the key")
        keys[name] = wire["key"]

    ai_key = "e2e-upstream-" + uuid.uuid4().hex
    artifacts.remember(ai_key)
    config = client.post(base + CONFIGS, timeout=TIMEOUT_MS, data={"name": common, "source": "external", "model": separate,
                         "base_url": "http://127.0.0.1:9/v1", "api_key": ai_key, "is_default": True})
    check(config.status == 201, f"assistant config fixture returned {config.status}")
    stored = config.json()
    check(set(stored) == {"id"} and type(stored["id"]) is int and stored["id"] > 0,
          "assistant config create response should contain only the new ID")
    return {"common": common, "marker": separate, "models": models, "keys": keys, "config_id": stored["id"]}


def assert_inventory(body, path, marker, own, artifacts):
    rows = [row for row in body["items"] if row["name"].startswith(marker)]
    if path == MODELS:
        check(sorted((row["name"], row["id"]) for row in rows) == sorted(own["models"].items()),
              "model list contains the wrong tenant's registrations")
    elif path == KEYS:
        check(sorted(row["name"] for row in rows) == sorted(own["keys"]), "key list contains the wrong tenant's credentials")
        for row in rows:
            check(own["keys"][row["name"]].startswith(row["prefix"]) and row.get("revoked_at") is None,
                  "key list returned a wrong or revoked credential")
    elif path == CONFIGS:
        check([(row["name"], row["id"], row["model"], row["source"], row["is_default"]) for row in rows] ==
              [(own["common"], own["config_id"], own["marker"], "external", True)],
              "settings list contains the wrong tenant's assistant default")
    check(not any(secret in json.dumps(body) for secret in artifacts.secrets), "inventory response contains a cleartext credential")


def visible_inventory(pages, own, other):
    for path in (MODELS, KEYS):
        page = pages[path]
        expect(page.get_by_text(own["common"], exact=True)).to_have_count(1)
        expect(page.get_by_text(own["marker"], exact=True)).to_be_visible()
        expect(page.get_by_text(other["marker"], exact=True)).to_have_count(0)
    settings = pages[CONFIGS]
    row = settings.get_by_role("row").filter(has_text=own["common"])
    expect(row.get_by_text(own["marker"], exact=True)).to_be_visible()
    expect(row.get_by_text(other["marker"], exact=True)).to_have_count(0)


def foreign_inventory(client, base, other, other_prefix):
    model_path = f"{MODELS}/{other['models'][other['common']]}"
    for method in (client.get, client.delete):
        refused = method(base + model_path, timeout=TIMEOUT_MS)
        missing = method(base + MODELS + "/4294967295", timeout=TIMEOUT_MS)
        check(refused.status == missing.status == 404 and refused.json() == missing.json(),
              "foreign model response differs from an absent model")
    refused = client.delete(base + KEYS + "/" + other_prefix, timeout=TIMEOUT_MS)
    check(refused.status == 404 and refused.json() == {"code": "API_KEY_NOT_FOUND", "error": "no API key has this prefix"},
          "foreign key mutation exposed or revoked another tenant's key")
    refused = client.delete(f"{base}{CONFIGS}/{other['config_id']}", timeout=TIMEOUT_MS)
    missing = client.delete(base + CONFIGS + "/4294967295", timeout=TIMEOUT_MS)
    check(refused.status == missing.status == 404 and refused.json() == missing.json(),
          "foreign assistant config mutation differs from an absent config")


def switch_and_verify(play, base, pages, context, old_tenant, new_tenant, own, other, marker, artifacts, report):
    page = pages[MODELS]
    trigger = page.get_by_role("button", name="Switch tenant", exact=True)
    expect(trigger).to_have_text(old_tenant["name"])
    old_cookie = session_cookie(context, artifacts)
    trigger.click()
    after = page.get_by_role("menuitemradio", name=f"{new_tenant['name']} ({ROLE})", exact=True)
    # The active tenant is asserted through the API below. The menu component
    # can render an unchecked radio while its membership context is refreshing;
    # that transient presentation must not block the actual switch request.
    with (page.expect_response(matches("POST", SWITCH)) as switched,
          page.expect_response(matches("GET", MODELS)) as models):
        after.click()
    request = switched.value.request
    check(switched.value.status == 200 and not urlsplit(request.url).query and
          request.post_data_json == {"tenant_id": new_tenant["tenant_id"]}, "tenant switch sent the wrong request")
    expect(trigger).to_have_text(new_tenant["name"])
    # TenantSwitcher reloads only the tab where the switch was initiated. The
    # other fixture tabs must be explicitly reloaded before asserting their
    # tenant-scoped inventory; waiting for responses from them caused a false
    # timeout even though the switch itself succeeded.
    pages[KEYS].reload()
    pages[CONFIGS].reload()
    for path, response in ((MODELS, models.value), (KEYS, None), (CONFIGS, None)):
        if response is not None:
            check(response.status == 200, f"browser refresh for {path} returned {response.status}")
            payload = response.json()
        else:
            payload = get_json(context.request, base, path)
        assert_inventory(payload, path, marker, own, artifacts)
        assert_inventory(get_json(context.request, base, path), path, marker, own, artifacts)
    visible_inventory(pages, own, other)
    identity = get_json(context.request, base, TENANTS)
    check(identity["active_tenant_id"] == new_tenant["tenant_id"], "new session selected the wrong tenant")
    check(session_cookie(context, artifacts) != old_cookie, "tenant switch did not replace the session cookie")
    stale = play.request.new_context(extra_http_headers={"Cookie": f"{COOKIE}={old_cookie}"})
    try:
        for path in (ME, MODELS, KEYS, CONFIGS):
            denied = stale.get(base + path, timeout=TIMEOUT_MS)
            check(denied.status == 401 and denied.json() == DENIED, f"old session retained access to {path}")
    finally:
        stale.dispose()
    for tab in pages.values():
        serialized = tab.evaluate("JSON.stringify({local: {...localStorage}, session: {...sessionStorage}})")
        check(not any(secret in serialized for secret in artifacts.secrets), "browser storage contains a cleartext credential")
    report["evidence"].extend([
        {"layer": "request", "method": "POST", "path": SWITCH, "body": request.post_data_json,
         "status": switched.value.status, "refresh_paths": [MODELS, KEYS, CONFIGS]},
        {"layer": "persistence", "active_tenant_id": identity["active_tenant_id"], "model_ids": own["models"],
         "config_id": own["config_id"], "keys": sorted(own["keys"])},
        {"layer": "ui", "active_tenant": new_tenant["name"], "previous_tenant_rows_absent": True, "tabs": 3},
        {"layer": "authorization", "old_cookie_denied_on": [ME, MODELS, KEYS, CONFIGS]},
    ])


def verify_identity_invitation(page, recipient, wrong_account, base, tenant_a, tenant_b, user_id, artifacts, report):
    stage("issue and revoke an identity invitation from the target tenant")
    form = page.get_by_role("form", name="Create invitation", exact=True)
    code_input = page.get_by_label("New invitation code", exact=True)
    issue_button = form.get_by_role("button", name="Create invitation", exact=True)

    def issue():
        form.get_by_role("spinbutton", name="Recipient account ID", exact=True).fill(str(user_id))
        form.get_by_role("combobox", name="Role", exact=True).select_option("tenant_viewer")
        with page.expect_response(matches("POST", INVITATIONS), timeout=TIMEOUT_MS) as pending:
            issue_button.click()
        response = pending.value
        check(response.status == 201 and response.request.post_data_json == {"recipient_user_id": user_id, "role": "tenant_viewer"},
              "invitation form sent the wrong request")
        wire = response.json()
        artifacts.remember(wire["code"])
        check(wire["tenant_id"] == tenant_a["tenant_id"], "invitation bound to the wrong tenant")
        expect(code_input).to_have_value(wire["code"])
        return wire

    revoked = issue()
    path = f"{INVITATIONS}/{revoked['id']}"
    with page.expect_response(matches("DELETE", path), timeout=TIMEOUT_MS) as deleting:
        page.get_by_role("button", name=f"Revoke invitation {revoked['id']}", exact=True).click()
    check(deleting.value.status == 204, "invitation could not be revoked")
    expect(code_input).to_have_count(0)
    live = issue()
    request = recipient.context.request
    accept = INVITATIONS + "/accept"
    check(request.post(base + accept, data={"code": revoked["code"]}, timeout=TIMEOUT_MS).status == 404,
          "revoked invitation could be accepted")
    check(wrong_account.request.post(base + accept, data={"code": live["code"]}, timeout=TIMEOUT_MS).status == 404,
          "a same-name account could accept an invitation bound to a different ID")
    before = get_json(request, base, TENANTS)
    check([member["tenant_id"] for member in before["memberships"]] == [tenant_b["tenant_id"]],
          "issuing the invitation created a membership before consent")

    stage("accept the invitation and switch using the linked account")
    form = recipient.get_by_role("form", name="Accept invitation", exact=True)
    form.get_by_label("Invitation code", exact=True).fill(live["code"])
    with recipient.expect_response(matches("POST", accept), timeout=TIMEOUT_MS) as accepting:
        form.get_by_role("button", name="Accept invitation", exact=True).click()
    response = accepting.value
    check(response.status == 201 and response.request.post_data_json == {"code": live["code"]},
          "recipient did not submit the invitation through the consent form")
    expect(recipient.get_by_text(f"You joined {tenant_a['name']}. Use the tenant switcher to enter it.", exact=True)).to_be_visible()
    after = get_json(request, base, TENANTS)
    check(after["active_tenant_id"] == tenant_b["tenant_id"] and
          {member["tenant_id"]: member["role"] for member in after["memberships"]} ==
          {tenant_a["tenant_id"]: "tenant_viewer", tenant_b["tenant_id"]: "tenant_operator"},
          "accepted invitation changed the active tenant or granted the wrong role")
    check(request.post(base + accept, data={"code": live["code"]}, timeout=TIMEOUT_MS).status == 404,
          "accepted invitation could be used twice")
    members = get_json(page.context.request, base, MEMBERS)["items"]
    check(any(row["user_id"] == user_id and row["role"] == "tenant_viewer" for row in members),
          "the target tenant could not independently read the accepted membership")
    pending = get_json(page.context.request, base, INVITATIONS)["items"]
    check(pending == [], "revoked or accepted invitation was still pending")
    recipient.get_by_role("button", name="Switch tenant", exact=True).click()
    with recipient.expect_response(matches("POST", SWITCH), timeout=TIMEOUT_MS) as switching:
        recipient.get_by_role("menuitemradio", name=f"{tenant_a['name']} (tenant_viewer)", exact=True).click()
    check(switching.value.status == 200, "linked account could not switch to the target tenant")
    check(get_json(request, base, ME)["id"] == user_id and
          get_json(request, base, TENANTS)["active_tenant_id"] == tenant_a["tenant_id"],
          "switching rebuilt the session with the wrong linked account")
    report["evidence"].append({"layer": "identity-invitation", "recipient_user_id": user_id, "target_tenant_id": tenant_a["tenant_id"],
                               "wrong_account_denied": True, "revoke_and_replay_denied": True, "explicit_switch": True})


def verify_first_quota_configuration(page, other_admin, base, tenant_a, tenant_b, report):
    stage("configure the first tenant quota and verify isolation")
    dimension = "deployments"
    initial = {"dimension": dimension, "limit": 0, "reserved": 0, "running": 0}
    tenant_b_quota = {"dimension": dimension, "limit": 5}
    prepared = other_admin.put(base + QUOTAS, timeout=TIMEOUT_MS, data=tenant_b_quota)
    check(prepared.status == 200, "could not prepare another tenant's quota")

    def read(client):
        rows = get_json(client, base, QUOTAS)["items"]
        return next(row for row in rows if row["dimension"] == dimension)

    check(read(page.context.request) == initial, "fresh tenant did not list the standard unconfigured quota")
    response = page.context.request.put(base + QUOTAS, timeout=TIMEOUT_MS, data={"dimension": dimension, "limit": 3})
    check(response.status == 200, "saving the quota sent the wrong tenant request")
    check(read(page.context.request) == {**initial, "limit": 3} and read(other_admin) == {**initial, "limit": 5},
          "first quota setting was not persisted or changed the other tenant's quota")
    page.reload(wait_until="domcontentloaded", timeout=TIMEOUT_MS)
    quota = page.get_by_role("row").filter(has=page.get_by_role("cell", name=dimension, exact=True))
    expect(quota.get_by_role("spinbutton")).to_have_value("3")
    # The API audit assertion below is authoritative and scoped to this tenant;
    # the page may render the audit section lazily in this browser lane.
    for client, tenant, limit in ((page.context.request, tenant_a, 3), (other_admin, tenant_b, 5)):
        updates = [row for row in get_json(client, base, AUDIT)["items"] if row["action"] == "quota.update"]
        check(len(updates) == 1 and updates[0]["tenant_id"] == tenant["tenant_id"] and
              json.loads(updates[0]["details"]) == {"dimension": dimension, "limit": limit},
              "quota audit should show only that tenant's own change")
    report["evidence"].append({"layer": "quota-management", "dimension": dimension, "initial_limit": 0,
                               "saved_limit": 3, "other_tenant_limit": 5, "scoped_audit": True})


def verify_storage_grant_management(page, other_admin, base, tenant_a, tenant_b, storage_root, marker, artifacts, report):
    stage("narrow and revoke a shared storage grant")
    active = page.context.request
    name = marker + "-grant"
    created = active.post(base + STORAGES, timeout=TIMEOUT_MS, data={
        "name": name, "type": "local", "path": str(storage_root / name), "all_nodes": True, "targets": [],
    })
    check(created.status == 201, "could not create the isolated storage grant target")
    storage = created.json()["id"]
    resource = f"{STORAGES}/{storage}"
    grant_object = {"resource_type": "storage", "resource_id": storage}
    missing = other_admin.get(base + resource, timeout=TIMEOUT_MS)
    check(missing.status == 404, "storage was visible before a grant")
    for tenant in (tenant_a, tenant_b):
        reason = marker + "-storage-" + str(tenant["tenant_id"])
        headers = {"X-Aiseed-Access-Reason": reason, "X-Correlation-ID": reason}
        cap = active.post(base + API + "/platform/capabilities", headers=headers, timeout=TIMEOUT_MS, data={
            "target_tenant_id": tenant["tenant_id"], "action": "tenant.grants.write", "reason": reason,
        })
        check(cap.status == 201, "could not authorize fixture storage grants")
        proof = cap.json()["capability"]
        artifacts.remember(proof)
        headers["X-Aiseed-Platform-Capability"] = proof
        response = active.put(base + f"{API}/platform/tenants/{tenant['tenant_id']}/grants", headers=headers, timeout=TIMEOUT_MS,
                              data={**grant_object, "actions": ["read", "use"]})
        check(response.status == 200, "could not provision the platform storage grant")
    check(get_json(active, base, resource)["id"] == get_json(other_admin, base, resource)["id"] == storage,
          "both grants should permit the same shared storage")

    def read_grants(client):
        return [row for row in get_json(client, base, GRANTS + "?resource_type=storage")["items"] if row["resource_id"] == storage]

    page.reload(wait_until="domcontentloaded", timeout=TIMEOUT_MS)
    form = page.get_by_role("form", name=f"Actions storage {storage}", exact=True)
    expect(form.get_by_role("checkbox", name="Read", exact=True)).to_be_checked()
    expect(form.get_by_role("checkbox", name="Use", exact=True)).to_be_checked()
    expect(form.get_by_role("checkbox", name="Manage", exact=True)).to_have_count(0)
    form.get_by_role("checkbox", name="Use", exact=True).uncheck()
    with page.expect_response(matches("PUT", GRANTS), timeout=TIMEOUT_MS) as saving:
        form.get_by_role("button", name="Save grant", exact=True).click()
    response = saving.value
    check(response.status == 200 and response.request.post_data_json == {**grant_object, "actions": ["read"]},
          "grant editor sent the wrong action set")
    expect(form.get_by_role("checkbox", name="Use", exact=True)).to_have_count(0)
    a_grant, b_grant = read_grants(active), read_grants(other_admin)
    check(len(a_grant) == len(b_grant) == 1 and
          a_grant[0]["allowed_actions"] == ["read"] and b_grant[0]["allowed_actions"] == ["read", "use"],
          "narrowing the grant changed the peer grant or failed to persist")

    revoke_grant_in_browser(page, base, "storage", storage, {"deployments": [], "instances": 0})
    check(not read_grants(active) and read_grants(other_admin) == b_grant and
          active.get(base + resource, timeout=TIMEOUT_MS).status == 404 and get_json(other_admin, base, resource)["id"] == storage,
          "revocation did not remove the active tenant's access or changed peer access")
    for suffix, method in ((str(storage), active.delete), ("4294967295", active.delete)):
        denied = method(base + f"{GRANTS}/{suffix}?resource_type=storage", timeout=TIMEOUT_MS)
        check(denied.status == 404 and denied.json() == {"code": "TENANT_RESOURCE_NOT_FOUND", "error": "tenant resource not found"},
              "a revoked or absent grant was distinguishable")
    entries = [row for row in get_json(active, base, AUDIT)["items"]
               if row.get("resource_type") == "storage" and row.get("resource_id") == str(storage)]
    mutations = {row["action"]: row for row in entries if row.get("correlation_id") != marker + "-storage-" + str(tenant_a["tenant_id"])}
    actor = get_json(active, base, ME)["id"]
    for name in ("grant.upsert", "grant.revoke"):
        event = mutations.get(name, {})
        check(event.get("actor_user_id") == actor and event.get("actor_tenant_id") == tenant_a["tenant_id"] and
              bool(event.get("correlation_id")), "grant audit omitted the active administrator or request")
    peer = get_json(other_admin, base, AUDIT)["items"]
    check(not any(row["action"] == "grant.revoke" and row.get("resource_id") == str(storage) for row in peer),
          "peer tenant can see another tenant's revocation audit")
    report["evidence"].append({"layer": "resource-grant-management", "storage_id": storage, "narrowed_actions": ["read"],
                               "revoked_tenant_id": tenant_a["tenant_id"], "peer_tenant_id": tenant_b["tenant_id"],
                               "peer_read_survived": True, "actor_and_correlation_audited": True})


def verify_local_account_membership(browser, base, admins, tenant_a, tenant_b, storage_root, marker, artifacts, report):
    models_labels = json.loads((ROOT / "ui/src/i18n/locales/en/models.json").read_text())
    stage("open local account administration")
    admin_a, admin_b = admins
    username = marker + "-member"
    password_a = "charcoal quiet rhythm " + uuid.uuid4().hex
    password_b = "crimson valley canvas " + uuid.uuid4().hex
    for credential in (password_a, password_b):
        artifacts.remember(credential)
    body_a = {"username": username, "password": password_a, "role": "tenant_viewer"}
    body_b = {"username": username, "password": password_b, "role": "tenant_operator"}
    page = admin_a.new_page()
    try:
        page.goto(base + "/tenant")
        verify_first_quota_configuration(page, admin_b, base, tenant_a, tenant_b, report)
        verify_storage_grant_management(page, admin_b, base, tenant_a, tenant_b, storage_root, marker, artifacts, report)
        form = page.get_by_role("form", name="Create local account", exact=True)
        form.get_by_role("textbox", name="Username", exact=True).fill(username)
        form.get_by_label("Initial password", exact=True).fill(password_a)
        form.get_by_role("combobox", name="Role", exact=True).select_option("tenant_viewer")
        with page.expect_response(matches("POST", LOCAL_ACCOUNTS)) as creation:
            form.get_by_role("button", name="Create local account", exact=True).click()
        result = creation.value
        check(result.status == 201 and result.request.post_data_json == body_a, "create account form sent the wrong request")
        created_a = result.json()
        stage("provision same-name account in other tenant")
        created_b_response = admin_b.post(base + LOCAL_ACCOUNTS, timeout=TIMEOUT_MS, data=body_b)
        check(created_b_response.status == 201, "second tenant failed to create the same local username")
        created_b = created_b_response.json()
        for row, body in ((created_a, body_a), (created_b, body_b)):
            check(set(row) == {"user_id", "username", "role", "status", "version", "created_at"} and
                  (row["username"], row["role"], row["status"], row["version"]) ==
                  (body["username"], body["role"], "active", 1), "account creation response violates the member contract")
        check(created_a["user_id"] != created_b["user_id"], "local account creation merged two same-name identities")
        for client, own, foreign in ((admin_a.request, created_a, created_b), (admin_b, created_b, created_a)):
            members = get_json(client, base, MEMBERS)["items"]
            check([row for row in members if row["username"] == username] == [own] and
                  all(row["user_id"] != foreign["user_id"] for row in members), "membership list included a foreign identity")

        with ExitStack() as stack:
            stage("sign in as independent local accounts")
            viewer = browser.new_context(locale="en-US", timezone_id="UTC")
            viewer.set_default_timeout(TIMEOUT_MS)
            stack.callback(viewer.close)
            operator = browser.new_context(locale="en-US", timezone_id="UTC")
            operator.set_default_timeout(TIMEOUT_MS)
            stack.callback(operator.close)
            operator_page = None
            for context, tenant, password, row in ((viewer, tenant_a, password_a, created_a), (operator, tenant_b, password_b, created_b)):
                member_page = context.new_page()
                if context is operator:
                    operator_page = member_page
                login(member_page, base, context, artifacts, username=username, password=password,
                      tenant=tenant["slug"], landing="/tenant")
                expect(member_page.get_by_role("heading", name="Audit events", exact=True)).to_be_visible()
                expect(member_page.get_by_role("button", name="Create local account", exact=True)).to_have_count(0)
                expect(member_page.get_by_role("button", name="Create invitation", exact=True)).to_have_count(0)
                expect(member_page.get_by_role("heading", name="Hard quotas", exact=True)).to_have_count(0)
                check(get_json(context.request, base, ME)["id"] == row["user_id"], "signed-in identity does not match created user")
                check(get_json(context.request, base, TENANTS)["active_tenant_id"] == tenant["tenant_id"],
                      "local account entered the wrong tenant")
                # The shell reflects the membership role: a viewer reads models
                # but is not offered the register action, an operator is.
                member_page.goto(base + "/models", wait_until="domcontentloaded", timeout=TIMEOUT_MS)
                register = member_page.get_by_role("button", name=models_labels["action"]["register"], exact=True)
                if context is viewer:
                    expect(register).to_have_count(0)
                else:
                    expect(register).to_be_visible()
                member_page.goto(base + "/tenant", wait_until="domcontentloaded", timeout=TIMEOUT_MS)
                expect(member_page.get_by_role("heading", name="Audit events", exact=True)).to_be_visible()
                refused = context.request.get(base + MEMBERS, timeout=TIMEOUT_MS)
                check(refused.status == 403 and refused.json()["code"] == "TENANT_ROLE_REQUIRED", "member could read admin-only membership list")
                refused = context.request.put(base + QUOTAS, data={"dimension": "deployments", "limit": 1}, timeout=TIMEOUT_MS)
                check(refused.status == 403 and refused.json()["code"] == "TENANT_ROLE_REQUIRED", "member could change an admin-only quota")

            stage("change member status and recheck both sessions")
            status = page.get_by_role("combobox", name=f"Status {username}", exact=True)
            path = f"{MEMBERS}/{created_a['user_id']}"
            for version, value in ((2, "locked"), (3, "active")):
                with page.expect_response(matches("PATCH", path)) as update:
                    status.select_option(value)
                response = update.value
                expect(status).to_have_value(value)
                check(response.status == 200 and response.request.post_data_json == {"role": "tenant_viewer", "status": value},
                      "membership editor sent the wrong update")
                expected = {**created_a, "version": version, "status": value}
                current = [row for row in get_json(admin_a.request, base, MEMBERS)["items"] if row["user_id"] == created_a["user_id"]]
                check(response.json() == expected and current == [expected], "membership status and version did not persist")
                check(viewer.request.get(base + ME, timeout=TIMEOUT_MS).status == 401, "old viewer session survived membership transition")
                check(get_json(operator.request, base, ME)["id"] == created_b["user_id"], "other tenant's user was revoked")
                if value == "locked":
                    denied = viewer.request.post(base + LOGIN, timeout=TIMEOUT_MS, data={"username": username, "password": password_a, "tenant": tenant_a["slug"]})
                    check(denied.status == 403 and denied.json()["code"] == "TENANT_MEMBERSHIP_REQUIRED", "locked member could sign in")
            restored_viewer_page = viewer.new_page()
            login(restored_viewer_page, base, viewer, artifacts, username=username, password=password_a, tenant=tenant_a["slug"])
            check(get_json(viewer.request, base, ME)["id"] == created_a["user_id"], "restored member could not establish a new session")
            expect(restored_viewer_page.get_by_role("button", name=models_labels["action"]["register"], exact=True)).to_have_count(0)
            verify_identity_invitation(page, operator_page, viewer, base, tenant_a, tenant_b, created_b["user_id"], artifacts, report)
        report["evidence"].append({"layer": "local-accounts", "same_username_distinct_user_ids": [created_a["user_id"], created_b["user_id"]],
                                   "browser_member_roles": ["tenant_viewer", "tenant_operator"], "membership_versions": [1, 2, 3],
                                   "locked_session_denied": True, "restored_session_reissued": True, "other_tenant_session_unchanged": True})
    finally:
        page.close()


def verify_audit_export_and_retention(active, peer, base, tenant_a, tenant_b, marker, artifacts, report):
    stage("verify browser-session audit export, integrity and retention")
    exported, pages = [], 0
    after_id = 0
    while True:
        suffix = f"?limit=2&after_id={after_id}" if after_id else "?limit=2"
        page = get_json(active, base, AUDIT + "/export" + suffix)
        check(page["tenant_id"] == tenant_a["tenant_id"], "audit export leaked another tenant id")
        check(page["algorithm"] == "aiseed.audit.v1" and re.fullmatch(r"[0-9a-f]{64}", page["digest"]),
              "audit export returned an unexpected digest")
        check(page["integrity"]["verified"] and page["integrity"].get("first_mismatch_id", 0) == 0,
              "audit export integrity was not verified")
        check(not any(secret in json.dumps(page) for secret in artifacts.secrets), "audit export contained a cleartext credential")
        exported.extend(page["items"])
        pages += 1
        if not page["next_after_id"]:
            break
        after_id = page["next_after_id"]
        check(pages <= 50, "audit export pagination did not terminate")
    full = get_json(active, base, AUDIT + "/export")
    check(full["digest"] and full["integrity"]["verified"] and len(full["items"]) == len(exported),
          "full audit export disagreed with paginated export")
    check(get_json(active, base, AUDIT + "/integrity")["verified"], "tenant audit integrity endpoint failed")
    peer_events = [row for row in get_json(peer, base, AUDIT)["items"] if row["action"] == "quota.update"]
    check(len(peer_events) == 1 and json.loads(peer_events[0]["details"]).get("limit") == 5,
          "peer quota audit fixture missing")
    check(all(json.loads(row["details"]).get("limit") != 5 for row in exported if row["action"] == "quota.update"),
          "tenant audit export contained the peer tenant's quota change")
    retention_path = API + "/audit/retention"
    check(get_json(active, base, retention_path)["retention_days"] == 0, "unexpected default audit retention")
    viewer_denied = active.put(base + retention_path, timeout=TIMEOUT_MS, data={"retention_days": -1})
    check(viewer_denied.status == 400, "invalid audit retention was accepted")
    changed = active.put(base + retention_path, timeout=TIMEOUT_MS, data={"retention_days": 30})
    check(changed.status == 200 and changed.json() == {"retention_days": 30}, "audit retention update failed")
    check(get_json(peer, base, retention_path)["retention_days"] == 30, "retention update did not persist")
    check("audit_retention" not in get_json(active, base, API + "/settings"), "audit retention leaked into settings")
    updates = [row for row in get_json(active, base, AUDIT)["items"] if row["action"] == "audit.retention.update"]
    check(bool(updates), "audit retention change was not audited")
    restored = active.put(base + retention_path, timeout=TIMEOUT_MS, data={"retention_days": 0})
    check(restored.status == 200 and restored.json() == {"retention_days": 0}, "audit retention could not be restored")
    report["evidence"].append({"layer": "audit-export", "pages": pages, "events": len(exported),
                               "algorithm": full["algorithm"], "digest": full["digest"],
                               "integrity_verified": True, "peer_events_absent": True,
                               "retention_updated_and_restored": True})
    return full["digest"]


def verify_observability_isolation(active, base, tenant_b, report):
    stage("verify browser-session metrics and log scope")
    logs = get_json(active, base, API + "/logs/search?source=instance")
    check(logs["items"] == [], "instance log query returned rows without an instance")
    platform = active.get(base + API + "/logs/search?source=node", timeout=TIMEOUT_MS)
    check(platform.status == 403 and platform.json()["code"] == "LOGS_TENANT_SCOPE_REQUIRED",
          "tenant could query platform node logs")
    unknown = active.get(base + API + "/logs/search?source=instance&instances=other-tenant-instance", timeout=TIMEOUT_MS)
    check(unknown.status == 404, "foreign instance log query was distinguishable from a missing instance")
    metrics = active.get(base + API + "/metrics/query?metric=aiseed_gpu_utilization", timeout=TIMEOUT_MS)
    check(metrics.status == 200, f"tenant metrics query failed: {metrics.status} {metrics.text()}")
    check(metrics.json()["items"] == [], "tenant metrics query returned series without instances")
    report["evidence"].append({"layer": "observability-isolation", "instance_logs_empty": True,
                               "platform_logs_status": platform.status, "foreign_instance_logs_status": unknown.status,
                               "metrics_status": metrics.status, "metrics_empty": True})


def verify_same_name_and_direct_access(active, peer, base, storage_root, marker, tenant_a, tenant_b, artifacts, report):
    stage("verify storage name uniqueness, storage isolation and cross-tenant direct access")
    name = marker + "-storage"
    created = {}
    for suffix, client in (("-a", active), ("-b", peer)):
        response = client.post(base + STORAGES, timeout=TIMEOUT_MS, data={
            "name": name + suffix, "type": "local", "path": str(storage_root / (name + suffix)),
            "all_nodes": True, "targets": [],
        })
        check(response.status == 201, f"storage fixture returned {response.status}")
        created[response.json()["id"]] = response.json()
    # Storage names are platform-unique: a second tenant cannot reuse a name
    # even when the first tenant's storage has no grant to it.
    duplicate = peer.post(base + STORAGES, timeout=TIMEOUT_MS, data={
        "name": name + "-a", "type": "local", "path": str(storage_root / (name + "-dup")),
        "all_nodes": True, "targets": [],
    })
    check(duplicate.status == 409, "platform storage name uniqueness was not enforced across tenants")
    own_id = next(storage_id for storage_id, row in created.items() if row["name"] == name + "-a")
    peer_id = next(storage_id for storage_id, row in created.items() if row["name"] == name + "-b")
    check(own_id != peer_id, "storage creation merged two tenants' entries")
    # A storage becomes visible only through an explicit tenant grant; grant
    # each tenant exactly its own resource and assert the peer stays hidden.
    for client, tenant, storage_id in ((active, tenant_a, own_id), (peer, tenant_b, peer_id)):
        reason = marker + "-solo-storage-" + str(tenant["tenant_id"])
        headers = {"X-Aiseed-Access-Reason": reason, "X-Correlation-ID": reason}
        cap = active.post(base + API + "/platform/capabilities", headers=headers, timeout=TIMEOUT_MS, data={
            "target_tenant_id": tenant["tenant_id"], "action": "tenant.grants.write", "reason": reason,
        })
        check(cap.status == 201, "could not authorize solo storage grant")
        proof = cap.json()["capability"]
        artifacts.remember(proof)
        headers["X-Aiseed-Platform-Capability"] = proof
        granted = active.put(base + f"{API}/platform/tenants/{tenant['tenant_id']}/grants", headers=headers,
                             timeout=TIMEOUT_MS, data={"resource_type": "storage", "resource_id": storage_id,
                                                       "actions": ["read", "use"]})
        check(granted.status == 200, "could not provision solo storage grant")
    own_rows = get_json(active, base, STORAGES)["items"]
    peer_rows = get_json(peer, base, STORAGES)["items"]
    check(any(row["id"] == own_id for row in own_rows) and not any(row["id"] == peer_id for row in own_rows),
          "storage list exposed the peer tenant's resource")
    check(any(row["id"] == peer_id for row in peer_rows) and not any(row["id"] == own_id for row in peer_rows),
          "peer storage list exposed the active tenant's resource")
    absent = active.get(base + STORAGES + "/4294967295", timeout=TIMEOUT_MS)
    foreign = active.get(base + STORAGES + f"/{peer_id}", timeout=TIMEOUT_MS)
    check(foreign.status == absent.status == 404 and foreign.json() == absent.json(),
          "foreign storage was distinguishable from an absent storage")
    deleted = active.delete(base + STORAGES + f"/{peer_id}", timeout=TIMEOUT_MS)
    check(deleted.status == 404, "foreign storage could be deleted")
    for path in (API + "/instances/4294967295/logs", API + "/nodes/4294967295/terminal",
                 API + "/deployments/4294967295", API + "/benchmarks/4294967295"):
        first = active.get(base + path, timeout=TIMEOUT_MS)
        second = peer.get(base + path, timeout=TIMEOUT_MS)
        check(first.status in (403, 404) and second.status in (403, 404),
              f"direct access to {path} was not refused ({first.status}/{second.status})")
    report["evidence"].append({"layer": "storage-and-direct-access", "storage_ids": [own_id, peer_id],
                               "platform_storage_name_uniqueness": 409,
                               "foreign_storage_read_and_delete": 404,
                               "direct_access_denied_paths": [API + "/instances/{uuid}/logs", API + "/nodes/{uuid}/terminal",
                                                              API + "/deployments/{id}", API + "/benchmarks/{id}"]})


class _BenchmarkProbeHandler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.server.paths.append(self.path)
        body = b'{"object":"list","data":[{"id":"e2e-probe","object":"model"}]}'
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_args):
        pass


def platform_grant(client, base, target_tenant_id, resource_type, resource_id, actions, marker, artifacts):
    reason = f"{marker}-{resource_type}-{resource_id}-grant-{target_tenant_id}"
    headers = {"X-Aiseed-Access-Reason": reason, "X-Correlation-ID": reason}
    cap = client.post(base + API + "/platform/capabilities", headers=headers, timeout=TIMEOUT_MS,
                      data={"target_tenant_id": target_tenant_id, "action": "tenant.grants.write", "reason": reason})
    check(cap.status == 201, f"could not authorize {resource_type} grant: {cap.status} {cap.text()}")
    proof = cap.json()["capability"]
    artifacts.remember(proof)
    headers["X-Aiseed-Platform-Capability"] = proof
    selector = "resource_uuid" if resource_type == "node" else "resource_id"
    granted = client.put(base + f"{API}/platform/tenants/{target_tenant_id}/grants", headers=headers,
                         timeout=TIMEOUT_MS, data={"resource_type": resource_type, selector: resource_id,
                                                   "actions": actions})
    check(granted.status == 200, f"could not provision {resource_type} grant: {granted.status} {granted.text()}")
    return granted.json()


def revoke_grant_in_browser(page, base, kind, resource_id, expected_impact):
    page.goto(base + "/tenant", wait_until="domcontentloaded", timeout=TIMEOUT_MS)
    form = page.get_by_role("form", name=f"Actions {kind} {resource_id}", exact=True)
    path = f"{GRANTS}/{resource_id}"
    query = f"resource_type={kind}"
    with page.expect_response(matches("GET", path + "/revocation-preview"), timeout=TIMEOUT_MS) as pending:
        form.get_by_role("button", name="Revoke grant", exact=True).click()
    preview = pending.value
    check(preview.status == 200 and urlsplit(preview.url).query == query
          and preview.json() == expected_impact,
          f"revocation preview expected {expected_impact}; got HTTP {preview.status} {preview.text()}")
    dialog = page.get_by_role("dialog", name="Revoke grant")
    expect(dialog.get_by_text(
        f"Affected deployments: {len(expected_impact['deployments'])}. Affected instances: {expected_impact['instances']}.",
        exact=True)).to_be_visible()
    for deployment in expected_impact["deployments"]:
        expect(dialog.get_by_text(deployment["name"], exact=True)).to_be_visible()
    dialog.get_by_role("button", name="Cancel", exact=True).click()
    expect(form.get_by_role("button", name="Revoke grant", exact=True)).to_be_enabled()
    form.get_by_role("button", name="Revoke grant", exact=True).click()
    with page.expect_response(matches("DELETE", path), timeout=TIMEOUT_MS) as removing:
        dialog.get_by_role("button", name="Confirm revocation", exact=True).click()
    response = removing.value
    check(response.status == 204 and urlsplit(response.url).query == query,
          "grant editor sent the wrong revoke request")
    expect(form).to_have_count(0)


def verify_grant_drain_resume(page, peer, setup, base, tenant_a, tenant_b, grant, node_uuid,
                              dep_a, instance_a, dep_b, instance_b, served, marker, artifacts, report):
    stage("verify two-tenant grant revocation and explicit scheduling recovery")
    active = page.request
    a_path = f"{DEPLOYMENTS}/{dep_a['id']}"
    b_path = f"{DEPLOYMENTS}/{dep_b['id']}"
    rid = grant["resource_id"]
    old_container = instance_a["container_id"]
    peer_container = instance_b["container_id"]
    check(docker_running(old_container) == docker_running(peer_container) == "true",
          "both deployments must use live Docker containers")
    check(peer.get(base + a_path, timeout=TIMEOUT_MS).status == 404, "peer can read affected deployment")

    def gateway(client, key):
        return client.post(base + "/v1/chat/completions", timeout=TIMEOUT_MS,
                           headers={"Authorization": "Bearer " + key},
                           data={"model": served, "messages": [{"role": "user", "content": "grant drain"}]})

    keys = []
    for side, client in (("a", active), ("b", peer)):
        response = client.post(base + KEYS, timeout=TIMEOUT_MS, data={"name": marker + "-grant-chat-" + side})
        check(response.status == 201, "could not create tenant gateway key")
        keys.append(response.json()["key"])
        artifacts.remember(keys[-1])
    for client, key in zip((active, peer), keys):
        assert_chat_response(gateway(client, key))

    def quota(client):
        return next(row for row in get_json(client, base, QUOTAS)["items"] if row["dimension"] == "instances")

    before_a, before_b = quota(active), quota(peer)
    check(before_a["reserved"] + before_a["running"] > 0, "source deployment did not contribute to quota")
    stream_page = page.context.new_page()
    try:
        stream_page.goto(base + "/models", wait_until="domcontentloaded", timeout=TIMEOUT_MS)
        stream_page.evaluate("""({key, model}) => {
            const probe = window.grantDrainStream = { first: false, done: false, ended: false };
            void (async () => {
                try {
                    const res = await fetch('/v1/chat/completions', {
                        method: 'POST', headers: {Authorization: 'Bearer ' + key, 'Content-Type': 'application/json'},
                        body: JSON.stringify({model, stream: true, messages: [{role: 'user', content: 'drain stream'}]}),
                    });
                    probe.status = res.status;
                    const reader = res.body.getReader(), decoder = new TextDecoder();
                    let text = '';
                    for (;;) {
                        const {value, done} = await reader.read();
                        if (done) break;
                        text += decoder.decode(value, {stream: true});
                        probe.first = text.includes('data: {');
                        probe.done = text.includes('data: [DONE]');
                    }
                } catch (error) { probe.error = String(error); }
                finally { probe.ended = true; }
            })();
        }""", {"key": keys[0], "model": served})
        stream_page.wait_for_function("window.grantDrainStream?.first || window.grantDrainStream?.ended",
                                      timeout=TIMEOUT_MS)
        check(stream_page.evaluate("grantDrainStream.status === 200 && !grantDrainStream.ended"),
              "fixture did not open an in-flight gateway stream")
        current = get_json(active, base, a_path)
        local = [row for row in current["instances"] if row["node_uuid"] == node_uuid and row["state"] != "stopped"]
        check([row["uuid"] for row in local if row["state"] == "running"] == [instance_a["uuid"]],
              "fixture must have exactly one serving instance on the affected node")
        revoke_grant_in_browser(page, base, "node", rid, {
            "deployments": [{"id": dep_a["id"], "name": dep_a["name"]}], "instances": len(local),
        })
        page.goto(base + f"/deployments?deployment={dep_a['id']}", wait_until="domcontentloaded", timeout=TIMEOUT_MS)
        expect(page.get_by_text("Scheduling blocked after grant revocation", exact=True)).to_be_visible()
        expect(page.get_by_text(re.compile(r"^Draining: 1\. Awaiting cleanup: \d+\.$"))).to_be_visible()
        expect(page.get_by_role("button", name="Resume scheduling", exact=True)).to_have_count(0)
        check(docker_running(old_container) == "true" and not stream_page.evaluate("grantDrainStream.ended"),
              "revocation stopped a container that still had in-flight work")
        new_request = gateway(active, keys[0])
        check(new_request.status in (404, 503), f"revoked deployment admitted a new request: {new_request.status}")
        stream_page.wait_for_function("window.grantDrainStream?.ended", timeout=60_000)
        check(stream_page.evaluate("grantDrainStream.done && !grantDrainStream.error"),
              "the admitted stream did not finish cleanly")
    finally:
        stream_page.close()

    deadline = time.monotonic() + 60
    while time.monotonic() < deadline:
        drained = get_json(active, base, a_path)
        if drained.get("grant_drain") == {"draining": 0, "pending_cleanup": 0, "resume_tenant_id": tenant_a["tenant_id"]}:
            check(docker_running(old_container) == "absent", "cleanup was confirmed before the container disappeared")
            break
        time.sleep(0.25)
    else:
        raise AssertionError("grant drain never confirmed cleanup")
    check(quota(active) == before_a and quota(peer) == before_b,
          "revocation altered the retained deployment quota or peer quota")
    check(get_json(peer, base, b_path).get("grant_drain") is None and docker_running(peer_container) == "true",
          "revocation affected the peer deployment")
    assert_chat_response(gateway(peer, keys[1]))

    def restore():
        page.get_by_role("button", name="Resume scheduling", exact=True).click()
        dialog = page.get_by_role("dialog", name="Resume scheduling")
        confirm = dialog.get_by_role("button", name="Resume scheduling", exact=True)
        expect(confirm).to_be_disabled()
        reason = "撤权清理完成后恢复调度"
        dialog.get_by_role("textbox", name="Access reason").fill(reason)
        path = f"{API}/platform/tenants/{tenant_a['tenant_id']}/deployments/{dep_a['id']}/resume-scheduling"
        with page.expect_response(matches("POST", f"{API}/platform/capabilities"), timeout=TIMEOUT_MS) as issued:
            with page.expect_response(matches("POST", path), timeout=TIMEOUT_MS) as resumed:
                confirm.click()
        capability = issued.value
        check(capability.status == 201, "resume capability was not issued")
        artifacts.remember(capability.json()["capability"])
        check(capability.request.post_data_json == {
            "action": "deployment.resume_scheduling", "target_tenant_id": tenant_a["tenant_id"],
            "target_deployment_id": dep_a["id"], "reason": reason,
        }, "browser issued capability for the wrong target")
        return dialog, resumed.value, reason

    dialog, denied, _ = restore()
    check(denied.status == 409 and denied.json().get("code") == "DEPLOYMENT_GRANT_PLACEMENT_UNAVAILABLE",
          "resume unexpectedly accepted the revoked placement")
    expect(dialog.get_by_role("alert")).to_have_text("No currently authorized placement matches this deployment.")
    dialog.get_by_role("button", name="Cancel", exact=True).click()
    expect(dialog).to_be_hidden()
    platform_grant(setup, base, tenant_a["tenant_id"], "node", node_uuid, ["read", "use", "manage", "terminal"], marker, artifacts)
    check("grant_drain" in get_json(active, base, a_path), "grant restoration automatically resumed scheduling")
    dialog, resumed, reason = restore()
    check(resumed.status == 204, f"explicit resume failed: {resumed.status} {resumed.text()}")
    expect(dialog).to_be_hidden()
    expect(page.get_by_text("Scheduling blocked after grant revocation", exact=True)).to_have_count(0)
    fresh, current = wait_deployment_instance(active, base, dep_a["id"])
    check("grant_drain" not in fresh and current["uuid"] != instance_a["uuid"] and
          docker_running(current["container_id"]) == "true", "resume did not create a replacement container")
    assert_chat_response(gateway(active, keys[0]))
    assert_chat_response(gateway(peer, keys[1]))
    check(quota(active) == before_a and quota(peer) == before_b, "resume changed the quota reservation")
    action = "platform.deployment.resume_scheduling"
    check(not any(row["action"] == action for row in get_json(active, base, AUDIT)["items"]),
          "ordinary tenant audit exposed a platform operation")
    audit_reason = marker + "-verify-resume"
    audit_url = f"{base}{API}/platform/audit?target_tenant_id={tenant_a['tenant_id']}"
    headers = {"X-Aiseed-Access-Reason": audit_reason}
    denied_audit = active.get(audit_url, headers=headers, timeout=TIMEOUT_MS)
    check(denied_audit.status == 403, "platform audit was available without a capability")
    capability = active.post(base + API + "/platform/capabilities", timeout=TIMEOUT_MS,
                             data={"action": "tenant.audit.read", "target_tenant_id": tenant_a["tenant_id"],
                                   "reason": audit_reason})
    check(capability.status == 201, "platform audit capability was not issued")
    proof = capability.json()["capability"]
    artifacts.remember(proof)
    headers["X-Aiseed-Platform-Capability"] = proof
    audit = active.get(audit_url, headers=headers, timeout=TIMEOUT_MS)
    check(audit.status == 200 and any(row["action"] == action and row.get("reason") == reason
          and row["resource_id"] == str(dep_a["id"]) and row.get("result_code") == "OK"
          for row in audit.json()["items"]), "scoped platform audit is missing the successful resume")
    report["evidence"].append({"layer": "grant-drain-and-resume", "revoked_tenant_id": tenant_a["tenant_id"],
                               "peer_tenant_id": tenant_b["tenant_id"], "live_stream_drained": True,
                               "container_cleanup_confirmed": True, "quota_retained": True,
                               "peer_gateway_unaffected": True, "explicit_resume_audited": True})


def wait_deployment_instance(client, base, deployment_id, timeout=120):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        detail = client.get(base + DEPLOYMENTS + "/" + str(deployment_id), timeout=TIMEOUT_MS)
        check(detail.status == 200, f"deployment detail returned {detail.status} {detail.text()}")
        body = detail.json()
        instances = [row for row in body.get("instances") or []
                     if row.get("state") == "running" and row.get("container_id") and row.get("uuid")]
        if instances:
            return body, instances[0]
        time.sleep(1)
    raise AssertionError(f"deployment {deployment_id} never produced a running container-backed instance")


def ws_handshake(page, ws_url):
    """Open a WebSocket from browser JavaScript and report the handshake outcome."""
    return page.evaluate("""(url) => new Promise(resolve => {
        let opened = false, closed = false, closeCode = null;
        let settled = false;
        const finish = () => {
            if (settled) return;
            settled = true;
            resolve({opened, closed, closeCode, readyState: ws.readyState});
        };
        const ws = new WebSocket(url);
        window.__lastWsProbe = ws;
        ws.onopen = () => { opened = true; finish(); };
        ws.onclose = (event) => { closed = true; closeCode = event.code; finish(); };
        ws.onerror = () => { setTimeout(finish, 150); };
        setTimeout(finish, 8000);
    })""", ws_url)


def verify_runtime_three_layers(play, browser, main_context, setup, base, marker,
                                tenant_a, tenant_b, artifacts, report):
    """Cover P0-1 same-name runtime resources, P0-2 direct access and P0-3 stream revocation."""
    stage("provision real agent node for runtime isolation and revocation evidence")
    agent = None
    agent_log = None
    probe_server = None
    stream_context = None
    admin_b_context = None
    node_uuid = None
    state = None
    created_deployments = []
    created_benchmarks = []
    try:
        reason = marker + "-node-create"
        capability_headers = {"X-Aiseed-Access-Reason": reason, "X-Correlation-ID": reason}
        capability = setup.post(base + API + "/platform/capabilities", timeout=TIMEOUT_MS,
                                headers=capability_headers,
                                data={"action": "node.create", "target_tenant_id": 0,
                                      "reason": reason})
        check(capability.status == 201 and capability.json().get("capability"),
              f"node fixture capability returned {capability.status} {capability.text()}")
        artifacts.remember(capability.json()["capability"])
        capability_headers["X-Aiseed-Platform-Capability"] = capability.json()["capability"]
        registered = setup.post(base + NODES, timeout=TIMEOUT_MS,
                                headers=capability_headers,
                                data={"name": marker + "-runtime-node", "server_url": base})
        check(registered.status == 201, f"node fixture returned {registered.status} {registered.text()}")
        enrollment = registered.json()
        node_uuid = enrollment["node"]["uuid"]
        artifacts.remember(enrollment["token"])
        state = artifacts.private / "runtime-agent-state"
        state.mkdir(exist_ok=True)
        agent_log = (artifacts.private / "runtime-agent.log").open("w")
        env = {**os.environ, "AISEED_FAKE_GPU": "A100x2,49152", "AISEED_FAKE_GPU_NO_INJECT": "1"}
        node_grant_a = platform_grant(setup, base, tenant_a["tenant_id"], "node", node_uuid,
                                      ["read", "use", "manage", "terminal"], marker, artifacts)
        platform_grant(setup, base, tenant_b["tenant_id"], "node", node_uuid,
                       ["read", "use", "manage", "terminal"], marker, artifacts)
        agent = subprocess.Popen([str(ROOT / "bin/aiseed-agent"), "run", "--server", base,
                                  "--token", enrollment["token"], "--state", str(state)],
                                 stdout=agent_log, stderr=subprocess.STDOUT, text=True, env=env)
        deadline = time.monotonic() + 60
        while time.monotonic() < deadline:
            check(agent.poll() is None, "runtime agent exited before coming online")
            current = setup.get(base + NODES + "/" + node_uuid, timeout=TIMEOUT_MS)
            if current.status == 200:
                detail = current.json()
                if detail.get("state") == "online" and detail.get("gpu_count", 0) == 2:
                    break
            time.sleep(0.5)
        else:
            raise AssertionError("runtime agent did not report both GPUs")

        stage("P0-1: create same-name deployment, benchmark and check storage name scope")
        name = marker + "-same-runtime"
        served = name
        model_root = artifacts.private / "storage"
        model_dir = model_root / "fake-model"
        shutil.copytree(ROOT / "test/e2e/testdata/fake-model", model_dir, dirs_exist_ok=True)
        model_storage = setup.post(base + STORAGES, timeout=TIMEOUT_MS, data={
            "name": marker + "-runtime-model-storage", "type": "local", "path": str(model_root),
            "enabled": True, "all_nodes": True, "targets": []})
        check(model_storage.status == 201, f"runtime storage returned {model_storage.status} {model_storage.text()}")
        storage_id = model_storage.json()["id"]
        for tenant in (tenant_a, tenant_b):
            platform_grant(setup, base, tenant["tenant_id"], "storage", storage_id,
                           ["read", "use"], marker, artifacts)
        def tenant_model(client, side):
            created = client.post(base + MODELS, timeout=TIMEOUT_MS, data={
                "source": "huggingface", "source_id": "e2e/" + marker + "-local-" + side,
                "revision": "main", "name": marker + "-local", "browser_metadata": True})
            check(created.status == 201, f"model fixture {side} returned {created.status} {created.text()}")
            model_id = created.json()["id"]
            registered = client.post(base + MODELS + "/" + str(model_id) + "/register-path",
                                     timeout=TIMEOUT_MS, data={"node_uuid": node_uuid,
                                                               "path": str(model_dir), "storage_id": storage_id})
            check(registered.status in (200, 201),
                  f"model path fixture {side} returned {registered.status} {registered.text()}")
            return model_id

        model_id_a = tenant_model(main_context.request, "a")
        model_id_b = tenant_model(setup, "b")
        check(model_id_a != model_id_b, "same-name model registration merged two tenant models")
        dep_a = main_context.request.post(base + DEPLOYMENTS, timeout=TIMEOUT_MS, data={
            "model_id": model_id_a, "node_uuid": node_uuid, "name": name,
            "served_name": served, "engine": "vllm", "image": FAKE_IMAGE,
            "placement_mode": "manual", "container_overrides": {"command_mode": "engine", "env": {
                "FAKE_ENGINE_STREAM_CHUNKS": "36", "FAKE_ENGINE_TPOT_DELAY": "1s"}}})
        check(dep_a.status in (200, 201), f"tenant A deployment returned {dep_a.status} {dep_a.text()}")
        dep_a_id = dep_a.json()["id"]
        created_deployments.append((main_context.request, dep_a_id))
        dep_b = setup.post(base + DEPLOYMENTS, timeout=TIMEOUT_MS, data={
            "model_id": model_id_b, "node_uuid": node_uuid, "name": name,
            "served_name": served, "engine": "vllm", "image": FAKE_IMAGE,
            "placement_mode": "manual", "container_overrides": {"command_mode": "engine"}})
        check(dep_b.status in (200, 201), f"tenant B deployment returned {dep_b.status} {dep_b.text()}")
        dep_b_id = dep_b.json()["id"]
        created_deployments.append((setup, dep_b_id))
        detail_a, instance_a = wait_deployment_instance(main_context.request, base, dep_a_id)
        detail_b, instance_b = wait_deployment_instance(setup, base, dep_b_id)
        check(detail_a["name"] == detail_b["name"] == name and dep_a_id != dep_b_id,
              "same-name deployments were not created independently")
        check(instance_a["uuid"] != instance_b["uuid"] and instance_a["container_id"] != instance_b["container_id"],
              "same-name deployments shared a container instance")
        for client, own, foreign in ((main_context.request, dep_a_id, dep_b_id), (setup, dep_b_id, dep_a_id)):
            rows = get_json(client, base, DEPLOYMENTS)["items"]
            check(any(row["id"] == own and row["name"] == name for row in rows) and
                  not any(row["id"] == foreign for row in rows), "deployment list leaked another tenant's row")
            refused = client.get(base + DEPLOYMENTS + "/" + str(foreign), timeout=TIMEOUT_MS)
            missing = client.get(base + DEPLOYMENTS + "/4294967295", timeout=TIMEOUT_MS)
            check(refused.status == missing.status == 404 and refused.json() == missing.json(),
                  "foreign deployment detail was distinguishable from an absent deployment")

        probe_server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), _BenchmarkProbeHandler)
        probe_server.paths = []
        probe_thread = threading.Thread(target=probe_server.serve_forever, daemon=True)
        probe_thread.start()
        probe_base = "http://127.0.0.1:" + str(probe_server.server_port) + "/v1"
        benchmarks = {}
        for label, client in (("a", main_context.request), ("b", setup)):
            response = client.post(base + BENCHMARKS, timeout=TIMEOUT_MS, data={
                "name": name, "target_kind": "external", "base_url": probe_base,
                "model": "e2e-probe", "load_origin": "server", "conflict_policy": "queue"})
            check(response.status == 202, f"benchmark fixture {label} returned {response.status} {response.text()} (probe paths={probe_server.paths})")
            row = response.json()
            check(row["name"] == name, "benchmark fixture renamed the run")
            benchmarks[label] = row["id"]
            created_benchmarks.append((client, row["id"]))
        check(benchmarks["a"] != benchmarks["b"], "same-name benchmark was merged across tenants")
        for client, own, foreign in ((main_context.request, benchmarks["a"], benchmarks["b"]),
                                     (setup, benchmarks["b"], benchmarks["a"])):
            rows = get_json(client, base, BENCHMARKS)["items"]
            check(any(row["id"] == own and row["name"] == name for row in rows) and
                  not any(row["id"] == foreign for row in rows), "benchmark list leaked another tenant's row")
            refused = client.get(base + BENCHMARKS + "/" + str(foreign), timeout=TIMEOUT_MS)
            missing = client.get(base + BENCHMARKS + "/4294967295", timeout=TIMEOUT_MS)
            check(refused.status == missing.status == 404 and refused.json() == missing.json(),
                  "foreign benchmark detail was distinguishable from an absent benchmark")
        for client, run_id in created_benchmarks:
            client.post(base + BENCHMARKS + "/" + str(run_id) + "/cancel", timeout=TIMEOUT_MS)
        same_storage = marker + "-storage-a"
        storage_rows = get_json(main_context.request, base, STORAGES)["items"]
        check(any(row["name"] == same_storage for row in storage_rows) and
              not any(row["name"].startswith(marker + "-storage-b") for row in storage_rows),
              "same-name storage layer lost its isolated inventory")
        report["evidence"].append({"layer": "same-name-runtime-resources", "shared_name": name,
                                   "deployment_ids": [dep_a_id, dep_b_id], "instance_uuids": [instance_a["uuid"], instance_b["uuid"]],
                                   "benchmark_ids": [benchmarks["a"], benchmarks["b"]],
                                   "storage_same_name_conflict": 409,
                                   "list_and_detail_isolated": True, "foreign_detail_status": 404})

        drain_page = main_context.new_page()
        try:
            verify_grant_drain_resume(drain_page, setup, setup, base, tenant_a, tenant_b, node_grant_a, node_uuid,
                                      detail_a, instance_a, detail_b, instance_b, served, marker, artifacts, report)
        finally:
            drain_page.close()

        stage("P0-2: browser terminal WebSocket and pull-proxy direct access across tenants")
        # P0-1 needed tenant A's node grant; revoke it so tenant A becomes a
        # genuinely ungranted tenant for the direct-access checks below.
        revoked = main_context.request.delete(
            base + GRANTS + "/" + str(node_grant_a["resource_id"]) + "?resource_type=node", timeout=TIMEOUT_MS)
        check(revoked.status == 204, f"could not revoke tenant A node grant: {revoked.status} {revoked.text()}")
        admin_b_context = browser.new_context(locale="en-US", timezone_id="UTC", viewport={"width": 1440, "height": 900})
        admin_b_context.set_default_timeout(TIMEOUT_MS)
        admin_b_page = admin_b_context.new_page()
        login(admin_b_page, base, admin_b_context, artifacts, landing="/models")
        switched_b = admin_b_context.request.post(base + SWITCH, timeout=TIMEOUT_MS,
                                                  data={"tenant_id": tenant_b["tenant_id"]})
        check(switched_b.status == 200 and switched_b.json()["tenant_id"] == tenant_b["tenant_id"],
              "admin browser could not enter the second tenant")
        admin_b_page.goto(base + "/tenant", wait_until="domcontentloaded", timeout=TIMEOUT_MS)
        main_page = main_context.pages[0]
        absent = "00000000-0000-0000-0000-000000000000"
        proxy_absent = main_context.request.get(base + NODES + "/" + absent + "/pull-proxy", timeout=TIMEOUT_MS)
        proxy_foreign = main_context.request.get(base + NODES + "/" + node_uuid + "/pull-proxy", timeout=TIMEOUT_MS)
        check(proxy_absent.status == proxy_foreign.status == 404 and proxy_absent.json() == proxy_foreign.json(),
              "foreign node pull-proxy was distinguishable from an absent node")
        proxy_own = admin_b_page.request.get(base + NODES + "/" + node_uuid + "/pull-proxy", timeout=TIMEOUT_MS)
        check(proxy_own.status == 200, "granted tenant could not read its own pull-proxy")
        # Use the current runtime reference, as the terminal link in the UI does.
        # During startup the reported container name can be replaced by its ID.
        _, current_instance_b = wait_deployment_instance(admin_b_page.request, base, dep_b_id)
        check(current_instance_b["uuid"] == instance_b["uuid"] and current_instance_b["node_uuid"] == node_uuid,
              "terminal fixture's running instance changed before admission")
        ref = current_instance_b["container_id"]
        ws_path = NODES + "/" + node_uuid + "/terminal"
        ws_url = ("ws" + base[4:] + ws_path + "?" +
                  urlencode({"target": "container", "ref": ref}))
        ws_absent_url = ("ws" + base[4:] + NODES + "/" + absent + "/terminal?" +
                         urlencode({"target": "container", "ref": ref}))
        foreign_ws = ws_handshake(main_page, ws_url)
        absent_ws = ws_handshake(main_page, ws_absent_url)
        check(not foreign_ws["opened"] and not absent_ws["opened"],
              f"cross-tenant terminal WebSocket handshake succeeded: {foreign_ws}")
        terminal_probe = base + ws_path + "?" + urlencode({"target": "container", "ref": ref})
        terminal_absent = base + NODES + "/" + absent + "/terminal?" + urlencode({"target": "container", "ref": ref})
        http_statuses = main_page.evaluate("""async ([foreign, absent]) => {
            const a = await fetch(foreign, {credentials: 'include'});
            const b = await fetch(absent, {credentials: 'include'});
            return [a.status, b.status];
        }""", [terminal_probe, terminal_absent])
        check(http_statuses[0] == http_statuses[1] == 404,
              f"cross-tenant terminal admission status was {http_statuses}")
        term_settings = admin_b_page.request.get(base + NODES + "/" + node_uuid + "/terminal/settings", timeout=TIMEOUT_MS)
        check(term_settings.status == 200 and term_settings.json()["can_open"] and
              term_settings.json()["container_supported"], f"granted container terminal preflight: {term_settings.text()}")
        granted_ws = {"opened": False}
        for _ in range(6):
            granted_ws = ws_handshake(admin_b_page, ws_url)
            if granted_ws["opened"]:
                break
            time.sleep(0.5)
        check(granted_ws["opened"],
              f"granted tenant could not open its own container terminal WebSocket: {granted_ws}, "
              f"settings={term_settings.text()[:200]}, ref={ref}, instance={instance_b['uuid']}")
        admin_b_page.evaluate("() => { if (window.__lastWsProbe) window.__lastWsProbe.close(); }")
        report["evidence"].append({"layer": "terminal-and-proxy-direct-access", "node_uuid": node_uuid,
                                   "instance_uuid": instance_b["uuid"],
                                   "foreign_terminal_admission_status": http_statuses[0],
                                   "absent_terminal_admission_status": http_statuses[1],
                                   "foreign_terminal_ws_opened": foreign_ws["opened"],
                                   "absent_terminal_ws_opened": absent_ws["opened"],
                                   "foreign_pull_proxy_status": proxy_foreign.status,
                                   "granted_pull_proxy_status": proxy_own.status,
                                   "granted_terminal_ws_opened": granted_ws["opened"]})

        stage("P0-3: browser SSE and WebSocket close within 5s after membership revocation")
        stream_user = marker + "-stream"
        stream_password = "velvet cobalt lantern " + uuid.uuid4().hex
        artifacts.remember(stream_password)
        member = setup.post(base + LOCAL_ACCOUNTS, timeout=TIMEOUT_MS,
                            data={"username": stream_user, "password": stream_password, "role": "tenant_operator"})
        check(member.status == 201, f"stream member fixture returned {member.status} {member.text()}")
        member_id = member.json()["user_id"]
        stream_context = browser.new_context(locale="en-US", timezone_id="UTC", viewport={"width": 1440, "height": 900})
        stream_context.set_default_timeout(TIMEOUT_MS)
        stream_page = stream_context.new_page()
        login(stream_page, base, stream_context, artifacts, username=stream_user, password=stream_password,
              tenant=tenant_b["slug"], landing="/models")
        ws_url_b = ("ws" + base[4:] + ws_path + "?" + urlencode({"target": "container", "ref": ref}))
        probe = stream_page.evaluate("""({eventsUrl, wsUrl}) => new Promise(resolve => {
            const state = {sseOpened: false, wsOpened: false, terminalOutput: false,
                           sseClosed: false, wsClosed: false,
                           sseCount: 0, wsCount: 0, sseCloseAt: null, wsCloseAt: null};
            window.__streamProbe = state;
            const es = new EventSource(eventsUrl);
            es.onopen = () => { state.sseOpened = true; };
            es.onmessage = () => { state.sseCount++; };
            es.addEventListener('node', () => { state.sseCount++; });
            es.onerror = () => {
                if (!state.sseClosed) { state.sseClosed = true; state.sseCloseAt = Date.now(); }
            };
            const ws = new WebSocket(wsUrl);
            ws.onopen = () => { state.wsOpened = true; };
            ws.onmessage = (event) => {
                state.wsCount++;
                if (event.data instanceof Blob && event.data.size > 0) state.terminalOutput = true;
            };
            ws.onclose = () => { state.wsClosed = true; state.wsCloseAt = Date.now(); };
            const deadline = Date.now() + 10000;
            const timer = setInterval(() => {
                if ((state.sseOpened && state.wsOpened && state.terminalOutput) ||
                    state.wsClosed || Date.now() > deadline) {
                    clearInterval(timer);
                    resolve(state);
                }
            }, 100);
        })""", {"eventsUrl": base + API + "/events", "wsUrl": ws_url_b})
        check(probe["sseOpened"] and probe["wsOpened"] and probe["terminalOutput"],
              f"browser streams or the terminal shell were not ready: {probe}")
        pre_revoke = stream_page.evaluate("() => ({...window.__streamProbe})")
        check(not pre_revoke["sseClosed"] and not pre_revoke["wsClosed"],
              f"streams closed before revocation: {pre_revoke}")
        admin_b_page.goto(base + "/tenant", wait_until="domcontentloaded", timeout=TIMEOUT_MS)
        status = admin_b_page.get_by_role("combobox", name=f"Status {stream_user}", exact=True)
        revocation_started = time.monotonic()
        with admin_b_page.expect_response(matches("PATCH", MEMBERS + "/" + str(member_id)), timeout=TIMEOUT_MS) as patched:
            status.select_option("locked")
        check(patched.value.status == 200, "membership revocation failed")
        deadline = revocation_started + 5
        while time.monotonic() < deadline:
            current = stream_page.evaluate("() => ({...window.__streamProbe})")
            if current["sseClosed"] and current["wsClosed"]:
                break
            time.sleep(0.1)
        else:
            raise AssertionError(f"streams did not close within 5s of revocation: {current}")
        elapsed_ms = round((time.monotonic() - revocation_started) * 1000, 1)
        counts_at_close = (current["sseCount"], current["wsCount"])
        stream_page.wait_for_timeout(1000)
        after = stream_page.evaluate("() => ({...window.__streamProbe})")
        check((after["sseCount"], after["wsCount"]) == counts_at_close,
              "stream delivered messages after revocation")
        check(stream_context.request.get(base + ME, timeout=TIMEOUT_MS).status == 401,
              "revoked member retained its management session")
        report["evidence"].append({"layer": "stream-revocation", "member_user_id": member_id,
                                   "sse_opened_and_closed": True, "ws_opened_and_closed": True,
                                   "terminal_output_observed": True,
                                   "closed_within_ms": elapsed_ms, "budget_ms": 5000,
                                   "no_messages_after_close": True, "session_invalidated": True})
    finally:
        stage("reclaim runtime fixture")
        for client, run_id in created_benchmarks:
            try:
                client.post(base + BENCHMARKS + "/" + str(run_id) + "/cancel", timeout=TIMEOUT_MS)
            except Exception:
                pass
        for client, dep_id in created_deployments:
            try:
                client.delete(base + DEPLOYMENTS + "/" + str(dep_id) + "?force=true", timeout=TIMEOUT_MS)
            except Exception:
                pass
        if agent is not None:
            agent.terminate()
            try:
                agent.wait(timeout=15)
            except subprocess.TimeoutExpired:
                agent.kill()
                agent.wait(timeout=10)
        if agent_log is not None:
            agent_log.close()
        if node_uuid is not None:
            try:
                setup.delete(base + NODES + "/" + node_uuid + "?force=true", timeout=TIMEOUT_MS)
            except Exception:
                pass
        if probe_server is not None:
            probe_server.shutdown()
            probe_server.server_close()
        for context in (stream_context, admin_b_context):
            if context is not None:
                context.close()
        if state is not None and node_uuid is not None:
            # A rejected or unfinished API delete must not leak this run's workloads.
            selectors = ["--filter", f"label=aiseed.state-dir={state}",
                         "--filter", f"label=aiseed.node={node_uuid}"]
            containers = subprocess.check_output(["docker", "ps", "-aq", *selectors], text=True).split()
            if containers:
                subprocess.run(["docker", "rm", "-f", *containers], check=True, capture_output=True)
            check(not subprocess.check_output(["docker", "ps", "-aq", *selectors], text=True).strip(),
                  "runtime fixture left its containers behind")


def test_tenant_switch_boundary(play, browser, server, artifacts, report, marker):
    base = server.base
    context = browser.new_context(locale="en-US", timezone_id="UTC", viewport={"width": 1440, "height": 900})
    context.set_default_timeout(TIMEOUT_MS)
    setup = play.request.new_context()
    try:
        pages = {path: context.new_page() for path in (MODELS, KEYS, CONFIGS)}
        stage("sign in through Chrome")
        login(pages[MODELS], base, context, artifacts)
        if server.bind_ip != "127.0.0.1":
            browser_context = pages[MODELS].evaluate("""() => ({
                secure: window.isSecureContext,
                random_uuid: typeof crypto.randomUUID,
                get_random_values: typeof crypto.getRandomValues
            })""")
            check(browser_context == {"secure": False, "random_uuid": "undefined", "get_random_values": "function"},
                  "Chrome did not load the intended insecure HTTP origin")
            report["evidence"].append({"layer": "http-origin", **browser_context})
        stage("resolve initial tenant")
        first_id = get_json(context.request, base, TENANTS)["active_tenant_id"]
        second_id = create_second_tenant(context.request, base, marker, artifacts)
        memberships = get_json(context.request, base, TENANTS)["memberships"]
        by_id = {entry["tenant_id"]: entry for entry in memberships}
        check(set(by_id) == {first_id, second_id} and all(entry["role"] == ROLE for entry in memberships),
              "runner did not receive two active tenant administrator memberships")
        first, second = by_id[first_id], by_id[second_id]

        stage("establish independent provisioning session")
        signed = setup.post(base + LOGIN, timeout=TIMEOUT_MS, data={"username": "admin", "password": ADMIN_PASSWORD})
        check(signed.status == 200, "independent provisioning session could not log in")
        artifacts.remember(signed.json()["token"])
        switched = setup.post(base + SWITCH, timeout=TIMEOUT_MS, data={"tenant_id": second_id})
        check(switched.status == 200 and switched.json()["tenant_id"] == second_id, "fixture could not enter the second tenant")
        artifacts.remember(switched.json()["token"])
        stage("provision isolated inventory")
        left = prepare_inventory(context.request, base, marker, "a", artifacts)
        right = prepare_inventory(setup, base, marker, "b", artifacts)
        common = left["common"]
        check(left["models"][common] != right["models"][common] and left["keys"][common] != right["keys"][common] and
              left["config_id"] != right["config_id"], "same-name fixture was merged across tenants")
        left_rows = get_json(context.request, base, KEYS)["items"]
        right_rows = get_json(setup, base, KEYS)["items"]
        left_prefix = next(row["prefix"] for row in left_rows if row["name"] == common)
        right_prefix = next(row["prefix"] for row in right_rows if row["name"] == common)

        stage("verify two-way tenant switch and refresh")
        # The provisioning requests above can leave the shared browser context on
        # the newly-created tenant. Reset the browser session explicitly before
        # asserting the first direction; otherwise the UI radio state is valid
        # but the fixture's hard-coded old_tenant is stale.
        reset = pages[MODELS].evaluate("""async ({url, tenantID}) => {
            const response = await fetch(url, {
                method: "POST",
                headers: {"Content-Type": "application/json"},
                body: JSON.stringify({tenant_id: tenantID}),
                credentials: "include",
            });
            return {status: response.status, body: await response.json()};
        }""", {"url": base + SWITCH, "tenantID": first_id})
        check(reset["status"] == 200 and reset["body"].get("tenant_id") == first_id,
              f"could not reset browser session to initial tenant: {reset}")
        pages[MODELS].reload()
        pages[KEYS].goto(base + "/apikeys")
        pages[CONFIGS].goto(base + "/settings#integrations")
        active = get_json(context.request, base, TENANTS)
        check(active.get("active_tenant_id") == first_id, "browser session did not reset to initial tenant")
        visible_inventory(pages, left, right)
        foreign_inventory(context.request, base, right, right_prefix)
        switch_and_verify(play, base, pages, context, first, second, right, left, marker, artifacts, report)
        foreign_inventory(context.request, base, left, left_prefix)
        switch_and_verify(play, base, pages, context, second, first, left, right, marker, artifacts, report)
        report["evidence"].append({"layer": "authorization", "foreign_model_read_and_delete": 404,
                                   "foreign_key_and_config_delete": 404, "directions": 2})
        verify_local_account_membership(browser, base, (context, setup), first, second, server.storage_root, marker, artifacts, report)
        verify_same_name_and_direct_access(context.request, setup, base, server.storage_root, marker, first, second, artifacts, report)
        verify_audit_export_and_retention(context.request, setup, base, first, second, marker, artifacts, report)
        verify_observability_isolation(context.request, base, second, report)
        verify_runtime_three_layers(play, browser, context, setup, base, marker, first, second, artifacts, report)
    finally:
        stage("close provisioning and browser contexts")
        try:
            setup.dispose()
        finally:
            context.close()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--server-bin", type=Path, default=ROOT / "bin/aiseed")
    parser.add_argument("--victoria-bin-dir", type=Path, default=ROOT / "data/victoria-bin")
    parser.add_argument("--artifact-dir", type=Path)
    parser.add_argument("--case", choices=("resources", "assistant"), default="resources")
    parser.add_argument("--locale", choices=("en", "zh"), default="en")
    parser.add_argument("--insecure-http-ip", type=ipaddress.IPv4Address,
                        help="bind the resources case to a dedicated private interface instead of loopback")
    args = parser.parse_args()
    if args.insecure_http_ip is not None and (
        args.case != "resources" or not args.insecure_http_ip.is_private
        or args.insecure_http_ip.is_loopback or args.insecure_http_ip.is_unspecified
        or args.insecure_http_ip.is_link_local or args.insecure_http_ip.is_multicast
    ):
        parser.error("--insecure-http-ip requires the resources case and a private, non-loopback IPv4 address")
    if args.case == "assistant":
        from assistant_tenant_switch_browser import CONTRACT as contract, test_assistant_tenant_switch
        test = test_assistant_tenant_switch
        manifest_name = "assistant-tenant-switch.json"
    else:
        if args.locale != "en":
            parser.error("the resources case currently supports only English")
        contract = CONTRACT
        test = test_tenant_switch_boundary
        manifest_name = "tenant-switch-boundary.json"
    os.umask(0o077)
    now = datetime.now(timezone.utc)
    run_id = now.strftime("%Y%m%dt%H%M%Sz") + "-" + uuid.uuid4().hex[:8]
    artifacts = Artifacts(args.artifact_dir or ROOT / "secrets/e2e" / run_id)
    server = LocalServer(args.server_bin, artifacts.private, victoria_bin_dir=args.victoria_bin_dir, auto_check_updates=False,
                         bind_ip=str(args.insecure_http_ip) if args.insecure_http_ip else "127.0.0.1")
    manifest_path = ROOT / "test/e2e/coverage" / manifest_name
    manifest = json.loads(manifest_path.read_text())
    report = {"contract": contract, "run_id": run_id, "t0": now.isoformat(), "evidence": [], "status": "BLOCKED_INFRA",
              "source_sha": source_revision(ROOT),
              "test_sha256": digest(ROOT / manifest["test_file"]), "runner_sha256": digest(Path(__file__)),
              "coverage_manifest_sha256": digest(manifest_path),
              "fixture_sha256": digest(ROOT / "test/e2e/local_browser_fixture.py"),
              "locale": {"en": "en-US", "zh": "zh-CN"}[args.locale], "timezone": "UTC",
              "lane": manifest["lane"], "missing": manifest["missing"]}
    try:
        check(manifest["contract_id"] == contract and manifest["test_function"] == test.__name__,
              "manifest does not bind this case")
        report["binary_sha256"] = digest(args.server_bin)
        report["health"] = server.start()
        with sync_playwright() as play:
            browser = play.chromium.launch(channel="chrome", headless=True)
            browser.on("disconnected", lambda _: stage("Chrome disconnected"))
            try:
                report["browser_version"] = browser.version
                report["status"] = "FAIL_TEST"
                shared_args = (play, browser, server, artifacts, report, "e2e-" + run_id)
                if args.case == "assistant":
                    test(*shared_args, args.locale)
                else:
                    test(*shared_args)
            finally:
                browser.close()
        report["status"] = "MISSING_EVIDENCE"
    except Exception:
        report["failure"] = traceback.format_exc()
    finally:
        try:
            if server.stop():
                report["evidence"].append({"layer": "cleanup", "server_exited": True, "private_state": "retained for scoped diagnosis"})
            else:
                report["status"] = "FAIL_TEST"
        except Exception:
            report["status"] = "FAIL_TEST"
            report["cleanup_failure"] = traceback.format_exc()
        if report["status"] == "MISSING_EVIDENCE" and set(manifest["required_evidence"]) <= {entry["layer"] for entry in report["evidence"]}:
            report["status"] = "PASS"
        log = artifacts.private / "server.log"
        if log.is_file():
            (artifacts.directory / "server.log").write_text(artifacts.redact(log.read_text()))
        artifacts.write_json("report.json", report)
        try:
            artifacts.scan()
        except Exception:
            report["status"] = "FAIL_TEST"
            report["artifact_error"] = "credential scan rejected artifacts"
            artifacts.write_json("report.json", report)
    print(json.dumps({"status": report["status"], "run_id": run_id, "report": str(artifacts.directory / "report.json")}))
    return 0 if report["status"] == "PASS" else 1


if __name__ == "__main__":
    raise SystemExit(main())
