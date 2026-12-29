#!/usr/bin/env python3
"""Exercise the node health authorization dialog through Chrome and a real server.

Run after building AISeed: python3 -B test/e2e/assistant_node_diagnostics_browser.py
  --artifact-dir /tmp/aiseed-assistant-node-doctor-e2e
Requires system Chrome, Python Playwright and the fixed Victoria binaries.
"""

import argparse
from contextlib import ExitStack
import json
import os
from pathlib import Path
import secrets
import traceback
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

from assistant_fixture import AssistantEndpoint
from assistant_tenant_switch_browser import ASK, save_backend
from local_browser_fixture import Artifacts, LocalServer, ROOT, digest
from platform_token_read_revoke import check
from tenant_switch_boundary import API, NODES, TENANTS, TIMEOUT_MS, get_json, login, matches, platform_grant

CONTRACT = "aiseed/assistant/node-diagnostics-authorization"
CAPABILITIES = API + "/platform/capabilities"
PROOF = "x-aiseed-platform-capability"


def test_assistant_node_diagnostics(browser, server, artifacts, report, locale):
    def labels(namespace):
        return json.loads((ROOT / f"ui/src/i18n/locales/{locale}/{namespace}.json").read_text())

    marker = "e2e-doctor-" + secrets.token_hex(5)
    reason = f"Verify diagnostics for {marker}"
    base = server.base
    actions = labels("common")["actions"]
    health = labels("ai")["task"]["node.health"]["action"]
    reason_label = labels("tenant")["management"]["accessReason"]
    with ExitStack() as stack:
        context = browser.new_context(viewport={"width": 1440, "height": 900},
                                      locale={"en": "en-US", "zh": "zh-CN"}[locale])
        stack.callback(context.close)
        context.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(locale) + ");")
        page = context.new_page()
        page.set_default_timeout(TIMEOUT_MS)
        login(page, base, context, artifacts, landing="/nodes", locale=locale)
        client = context.request
        tenant = get_json(client, base, TENANTS)["active_tenant_id"]
        created_capability = client.post(base + CAPABILITIES, data={
            "action": "node.create", "target_tenant_id": 0, "reason": marker,
        }, timeout=TIMEOUT_MS)
        check(created_capability.status == 201, "node enrollment capability was not issued")
        proof = created_capability.json()["capability"]
        artifacts.remember(proof)
        created = client.post(base + NODES,
                              headers={PROOF: proof, "X-Aiseed-Access-Reason": marker, "X-Correlation-ID": marker},
                              timeout=TIMEOUT_MS,
                              data={"name": marker, "server_url": base})
        check(created.status == 201, "node fixture was not enrolled")
        artifacts.remember(created.json()["token"])
        node = created.json()["node"]["uuid"]
        platform_grant(client, base, tenant, "node", node, ["read"], marker, artifacts)
        persisted = get_json(client, base, f"{NODES}/{node}")
        check(persisted["uuid"] == node and persisted["name"] == marker, "node fixture did not persist")
        key = "test-upstream-" + secrets.token_hex(16)
        artifacts.remember(key)
        endpoint = stack.enter_context(AssistantEndpoint(marker, key))
        config = save_backend(client, base, marker, endpoint)
        report["evidence"].append({"layer": "persistence", "node": node, "configuration": config})
        page.reload(wait_until="domcontentloaded")
        page.get_by_role("row").filter(has_text=marker).get_by_role("button", name=marker, exact=True).click()
        health_button = page.get_by_role("button", name=health, exact=True)
        sent = []
        page.on("request", lambda req: sent.append(urlsplit(req.url).path)
                if req.method == "POST" and urlsplit(req.url).path in {CAPABILITIES, ASK} else None)
        health_button.click()
        dialog = page.get_by_role("dialog", name=f"{health} · {marker}", exact=True)
        confirm = dialog.get_by_role("button", name=actions["confirm"], exact=True)
        expect(confirm).to_be_disabled()
        dialog.get_by_label(reason_label).fill("   ")
        expect(confirm).to_be_disabled()
        dialog.get_by_role("button", name=actions["cancel"], exact=True).click()
        expect(dialog).not_to_be_visible()
        health_button.click()
        expect(dialog.get_by_label(reason_label)).to_have_value("")
        check(not sent, "opening or cancelling the dialog sent a protected POST")
        dialog.get_by_label(reason_label).fill(f"  {reason}  ")
        with page.expect_response(matches("POST", CAPABILITIES)) as authorized, \
                page.expect_response(matches("POST", ASK)) as asked:
            confirm.click()
        cap, ask = authorized.value, asked.value
        check(cap.status == 201 and cap.request.post_data_json == {
            "action": "node.doctor.read", "target_node_uuid": node, "reason": reason,
        }, "browser did not request authorization for the selected node and reason")
        proof = cap.json()["capability"]
        artifacts.remember(proof)
        check(ask.status == 200 and ask.request.post_data_json == {
            "permission_mode": "confirm", "task": "node.health", "node_uuid": node, "locale": locale,
        }
              and ask.request.header_value(PROOF) == proof, "assistant request lost the target or proof")
        check(sent == [CAPABILITIES, ASK], "browser repeated or reordered the protected requests")
        expect(dialog).not_to_be_visible()
        report["evidence"].extend([
            {"layer": "ui", "blank_reason_disabled": True, "cancel_sent_post": False},
            {"layer": "request", "action": "node.doctor.read", "grant_status": cap.status,
             "ask_status": ask.status, "same_node_and_proof": True},
        ])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--server-bin", type=Path, default=ROOT / "bin/aiseed")
    parser.add_argument("--victoria-bin-dir", type=Path, default=ROOT / "data/victoria-bin")
    parser.add_argument("--artifact-dir", type=Path, required=True)
    parser.add_argument("--locale", choices=("en", "zh"), default="en")
    args = parser.parse_args()
    os.umask(0o077)
    artifacts = Artifacts(args.artifact_dir)
    server = LocalServer(args.server_bin, artifacts.private, victoria_bin_dir=args.victoria_bin_dir,
                         auto_check_updates=False)
    manifest_path = ROOT / "test/e2e/coverage/assistant-node-diagnostics.json"
    manifest = json.loads(manifest_path.read_text())
    report = {"contract": CONTRACT, "locale": args.locale, "evidence": [], "status": "FAIL_TEST",
              "test_sha256": digest(Path(__file__)), "coverage_manifest_sha256": digest(manifest_path),
              "binary_sha256": digest(args.server_bin), "missing": manifest["missing"]}
    try:
        report["health"] = server.start()
        with sync_playwright() as play, play.chromium.launch(channel="chrome", headless=True) as browser:
            report["browser_version"] = browser.version
            test_assistant_node_diagnostics(browser, server, artifacts, report, args.locale)
        report["status"] = "MISSING_EVIDENCE"
    except Exception:
        report["failure"] = traceback.format_exc()
    finally:
        if server.stop():
            report["evidence"].append({"layer": "cleanup", "server_exited": True})
        if report["status"] == "MISSING_EVIDENCE" and set(manifest["required_evidence"]) <= {
            entry["layer"] for entry in report["evidence"]
        }:
            report["status"] = "PASS"
        artifacts.write_json("report.json", report)
        artifacts.scan()
    return 0 if report["status"] == "PASS" else 1


if __name__ == "__main__":
    raise SystemExit(main())
