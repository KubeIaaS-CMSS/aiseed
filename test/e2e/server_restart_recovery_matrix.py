#!/usr/bin/env python3
"""Real server restart recovery matrix (P0-5).

Restarts the actual server using the same SQLite data directory. The optional
benchmark lane kills the process while one evaluation is streaming and another
holds a quota reservation in the conflict queue.
"""
from __future__ import annotations

import argparse
import json
import secrets
import subprocess
import time
from pathlib import Path

from benchmark_fixture import BenchmarkEndpoint
from local_browser_fixture import ADMIN_PASSWORD, Artifacts, LocalServer, ROOT, http
from batch_restart_fixture import verify_batch_restart
import deployment_replica_fixture as replica_fixture


def check(condition, message):
    if not condition:
        raise AssertionError(message)


def login(server, username="admin", password=ADMIN_PASSWORD, tenant=None):
    credentials = {"username": username, "password": password}
    if tenant is not None:
        credentials["tenant"] = tenant
    status, body = http(server.base, "POST", "/api/v1/auth/login",
                        body=credentials)
    check(status == 200 and body and body.get("token"), f"login HTTP {status}")
    return body["token"]


def wait_running(server, token, deployment_id, timeout=120):
    deadline = time.monotonic() + timeout
    last = None
    while time.monotonic() < deadline:
        status, last = http(server.base, "GET", f"/api/v1/deployments/{deployment_id}", token)
        if status == 200:
            instances = [row for row in last.get("instances", [])
                         if row.get("state") == "running" and row.get("container_id")]
            if instances:
                return last
        time.sleep(0.5)
    raise AssertionError(f"deployment {deployment_id} did not return to running: {last!r}")


def check_benchmark_restart(server, token, artifacts):
    route = "/api/v1/benchmarks"
    dimension = "batch_benchmark_concurrency"
    audit_route = "/api/v1/tenant/audit"

    def request(method, path, credential, body=None, expected=200, headers=None):
        status, response = http(server.base, method, path, credential, body, extra_headers=headers)
        check(status == expected, f"{method} {path}: HTTP {status}, expected {expected}")
        return response

    def quota(credential, reserved, running):
        rows = request("GET", "/api/v1/tenant/quotas", credential)["items"]
        row = next(item for item in rows if item["dimension"] == dimension)
        check((row["limit"], row["reserved"], row["running"]) == (2, reserved, running),
              f"expected quota reserved={reserved}, running={running}, got {row}")
        return row

    request("PUT", "/api/v1/tenant/quotas", token, {"dimension": dimension, "limit": 2})
    owner_tenant_id = request("GET", "/api/v1/auth/tenants", token)["active_tenant_id"]
    admin = request("GET", "/api/v1/auth/me", token)
    peer_slug = "restart-peer"
    reason = "Verify tenant isolation across benchmark process restart"
    headers = {"X-Correlation-ID": "restart-matrix-peer", "X-Aiseed-Access-Reason": reason}
    cap = request("POST", "/api/v1/platform/capabilities", token, {
        "action": "tenant.create", "target_tenant_id": 0, "reason": reason,
    }, expected=201, headers=headers)["capability"]
    artifacts.remember(cap)
    peer = request("POST", "/api/v1/platform/tenants", token, {
        "slug": peer_slug, "name": peer_slug, "owner_user_id": admin["id"],
    }, expected=201, headers={**headers, "X-Aiseed-Platform-Capability": cap})
    setup = login(server)
    artifacts.remember(setup)
    scoped = request("POST", "/api/v1/auth/tenant/switch", setup, {"tenant_id": peer["id"]})["token"]
    artifacts.remember(scoped)
    peer_password = "Restart matrix " + secrets.token_urlsafe(24)
    artifacts.remember(peer_password)
    request("POST", "/api/v1/tenant/local-accounts", scoped, {
        "username": "observer", "password": peer_password, "role": "tenant_admin",
    }, expected=201)
    request("PUT", "/api/v1/tenant/quotas", scoped, {"dimension": dimension, "limit": 1})

    def quota_audit(credential, tenant_id, limit):
        rows = request("GET", audit_route, credential)["items"]
        matches = [row for row in rows if row["action"] == "quota.update" and
                   json.loads(row["details"]).get("dimension") == dimension]
        check(len(matches) == 1 and matches[0]["tenant_id"] == tenant_id and
              json.loads(matches[0]["details"]) == {"dimension": dimension, "limit": limit},
              "quota audit entry is missing or includes another tenant")
        check(request("GET", audit_route + "/integrity", credential)["verified"],
              "tenant audit chain failed integrity verification")
        return matches[0]

    def check_peer_isolation(*foreign_ids):
        peer_token = login(server, "observer", peer_password, peer_slug)
        artifacts.remember(peer_token)
        identity = request("GET", "/api/v1/auth/tenants", peer_token)
        check(identity["active_tenant_id"] == peer["id"] and
              {row["tenant_id"] for row in identity["memberships"]} == {peer["id"]},
              "observer must be an independent member of only the second tenant")
        for run_id in foreign_ids:
            request("GET", f"{route}/{run_id}", peer_token, expected=404)
        check(not request("GET", route, peer_token)["items"],
              "second tenant list contains the first tenant's benchmarks")
        rows = request("GET", "/api/v1/tenant/quotas", peer_token)["items"]
        row = next(item for item in rows if item["dimension"] == dimension)
        check((row["limit"], row["reserved"], row["running"]) == (1, 0, 0),
              f"second tenant quota changed: {row}")
        return {"foreign_details": [404] * len(foreign_ids), "listed_runs": 0, "quota": row}, quota_audit(peer_token, peer["id"], 1)

    vocabulary = {char: index for index, char in enumerate(
        "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 .,!?-")}
    tokenizer = request("POST", route + "/tokenizers/import", token,
                        {"model": {"type": "BPE", "vocab": vocabulary}})["tokenizer_ref"]
    with BenchmarkEndpoint(api_key="") as endpoint:
        def submit(name):
            return request("POST", route, token, {
                "name": name, "target_kind": "external", "base_url": endpoint.base,
                "model": endpoint.model, "load_origin": "server", "conflict_policy": "queue",
                "dataset": {"kind": "random", "input_tokens": 16, "output_tokens": 8},
                "mode": "grid", "search": {"concurrency": [1], "isl": [16], "osl": [8],
                                           "warmup_requests": 0, "requests_per_point_multiplier": 1},
                "tokenizer_source": "upload", "tokenizer_ref": tokenizer,
            }, expected=202)

        endpoint.hold_next_request()
        running = submit("restart-matrix-interrupted")
        check(endpoint.hold_reached.wait(25), "the first benchmark never sent a measured request")
        first_path = f"{route}/{running['id']}"
        pending = submit("restart-matrix-queued")
        second_path = f"{route}/{pending['id']}"
        check(request("GET", first_path, token)["state"] == "running", "first benchmark did not run")
        check(request("GET", second_path, token)["state"] == "queued", "second benchmark did not queue")
        before = quota(token, 1, 1)
        owner_audit_before = quota_audit(token, owner_tenant_id, 2)
        peer_before, peer_audit_before = check_peer_isolation(running["id"], pending["id"])

        # The next measured request belongs to the queued run if it was
        # recovered successfully. Hold it to observe its quota promotion.
        endpoint.hold_next_request()
        restart = server.restart(crash=True)
        signed_in = login(server)
        artifacts.remember(signed_in)
        recovered = request("POST", "/api/v1/auth/tenant/switch", signed_in, {"tenant_id": owner_tenant_id})
        check(recovered["tenant_id"] == owner_tenant_id, "original tenant was not selected after restart")
        recovered_token = recovered["token"]
        artifacts.remember(recovered_token)
        check(endpoint.hold_reached.wait(25), "queued benchmark never sent a measured request after restart")
        failed = request("GET", first_path, recovered_token)
        check(failed["state"] == "failed" and
              (failed.get("failure") or {}).get("code") == "BENCHMARK_SERVER_RESTARTED",
              "interrupted benchmark was not recovered as failed with the restart code")
        check(request("GET", second_path, recovered_token)["state"] == "running",
              "queued benchmark did not resume under its original ID")
        resumed = quota(recovered_token, 0, 1)
        owner_audit_after = quota_audit(recovered_token, owner_tenant_id, 2)
        peer_after, peer_audit_after = check_peer_isolation(running["id"], pending["id"])
        check(owner_audit_before == owner_audit_after and peer_audit_before == peer_audit_after,
              "tenant audit entries changed across restart")
        endpoint.release_held()
        latest = {}
        deadline = time.monotonic() + 25
        while time.monotonic() < deadline:
            latest = request("GET", second_path, recovered_token)
            if latest["state"] in ("done", "failed", "canceled"):
                break
            time.sleep(0.25)
        points = latest.get("points", [])
        check(latest.get("state") == "done" and len(points) == 1 and points[0]["success"] == 1,
              "recovered benchmark did not complete its single planned request")
        after = quota(recovered_token, 0, 0)
        upstream = endpoint.snapshot()
        check(len(upstream["requests"]) == 2 and upstream["completed"] == 1 and
              all(not item["validation"] for item in upstream["requests"]),
              "expected one interrupted upstream request and one successful request without replay")
        return recovered_token, {
            "state": "benchmark-and-reservation", "restart": restart,
            "interrupted_id": running["id"], "interrupted_code": failed["failure"]["code"],
            "recovered_id": pending["id"], "recovered_success": points[0]["success"],
            "upstream_requests": len(upstream["requests"]), "upstream_completed": upstream["completed"],
            "quota_before": before, "quota_after_admission": resumed, "quota_after_completion": after,
            "peer_isolation": {"before_restart": peer_before, "after_restart": peer_after},
            "audit": {"verified_before_and_after": True, "entries_unchanged": True,
                      "owner_event_id": owner_audit_after["id"], "peer_event_id": peer_audit_after["id"]},
        }


def run(args):
    artifacts = Artifacts(args.artifact_dir or ROOT / "secrets/e2e" / "server-restart-matrix")
    server = LocalServer(args.server_bin, artifacts.private, auto_check_updates=False,
                         victoria_bin_dir=args.victoria_bin_dir)
    result = {"contract": "aiseed/server/restart-recovery-matrix", "status": "NOT_RUN",
              "coverage": {"deployment": False, "batch": False, "benchmark": False, "reservation": False},
              "cases": [], "tenant_isolation": {}}
    holder = {"agent": None, "log": None}
    fixture_report = {"run_id": "restart-matrix", "containers": []}
    cleanup_token = None
    try:
        server.start()
        token_before = login(server); artifacts.remember(token_before)
        # A durable API object is intentionally created before killing the process.
        status, key = http(server.base, "POST", "/api/v1/apikeys", token_before,
                           {"name": "restart-matrix-durable"})
        check(status in (200, 201), f"API key fixture HTTP {status}")
        key_id = key.get("id")
        restart = server.restart()
        token_after = login(server); artifacts.remember(token_after)
        cleanup_token = token_after
        status, listed = http(server.base, "GET", "/api/v1/apikeys", token_after)
        check(status == 200, f"API key inventory after restart HTTP {status}")
        items = listed.get("items", listed if isinstance(listed, list) else [])
        check(any(item.get("id") == key_id or item.get("name") == "restart-matrix-durable" for item in items),
              "durable resource disappeared after server restart")
        result["restart"] = restart
        result["cases"].append({"state": "durable-control-plane", "before": True, "after": True,
                                "task_converged": True, "reservation": "not-applicable"})
        if args.runtime_fixture or args.batch_fixture:
            if not args.agent_bin:
                raise AssertionError("--agent-bin is required with --runtime-fixture")
            fixture_report.update({"fake_engine_image_id": subprocess.check_output(
                ["docker", "image", "inspect", "--format", "{{.Id}}", "aiseed/fake-engine:test"],
                text=True).strip()})
            fixture_report["run_id"] = "restart-matrix-" + str(server.process.pid)
            data = replica_fixture.create(server, token_after, fixture_report["run_id"],
                                          fixture_report, holder, args.agent_bin,
                                          artifacts.remember, 1, ttft_delay="5s" if args.batch_fixture else None)
            deployment_id = data["deployment"]["id"]
        if args.runtime_fixture:
            before_detail = wait_running(server, token_after, deployment_id)
            quota_before = http(server.base, "GET", "/api/v1/tenant/quotas", token_after)
            check(quota_before[0] == 200, f"quota inventory before restart HTTP {quota_before[0]}")
            result["cases"].append({"state": "deployment-before-restart",
                                    "deployment_id": deployment_id,
                                    "instances": len(before_detail.get("instances", [])),
                                    "quota": quota_before[1]})
            result["restart_fixture"] = server.restart()
            token_after_restart = login(server); artifacts.remember(token_after_restart)
            cleanup_token = token_after_restart
            after_detail = wait_running(server, token_after_restart, deployment_id)
            quota_after = http(server.base, "GET", "/api/v1/tenant/quotas", token_after_restart)
            check(quota_after[0] == 200, f"quota inventory after restart HTTP {quota_after[0]}")
            check(after_detail.get("tenant_id", before_detail.get("tenant_id")) ==
                  before_detail.get("tenant_id"), "deployment tenant changed across restart")
            result["coverage"]["deployment"] = True
            usage_preserved = quota_before[1] == quota_after[1]
            check(usage_preserved, "running deployment quota changed across restart")
            check({row["uuid"] for row in before_detail["instances"] if row["state"] == "running"} ==
                  {row["uuid"] for row in after_detail["instances"] if row["state"] == "running"},
                  "running deployment has different instances after restart")
            result["cases"].append({"state": "deployment-after-restart",
                                    "deployment_id": deployment_id,
                                    "instances": len(after_detail.get("instances", [])),
                                    "task_converged": True,
                                    "running_quota_preserved": usage_preserved,
                                    "quota_before": quota_before[1], "quota_after": quota_after[1]})
        if args.batch_fixture:
            wait_running(server, cleanup_token, deployment_id)
            batch_case = verify_batch_restart(server, cleanup_token, data["key"], data["body"]["served_name"])
            cleanup_token = login(server)
            artifacts.remember(cleanup_token)
            result["cases"].append(batch_case)
            result["coverage"]["batch"] = True
        if args.benchmark_fixture:
            active_token, benchmark_case = check_benchmark_restart(server, cleanup_token, artifacts)
            cleanup_token = active_token
            result["cases"].append(benchmark_case)
            result["coverage"].update(benchmark=True, reservation=True)
        # Stable running usage does not prove recovery from an outstanding reservation.
        for state, covered in result["coverage"].items():
            if covered:
                continue
            result["cases"].append({"state": state, "kill": "server process", "restart": "same SQLite",
                                    "task_converged": "NOT_COVERED",
                                    "reservation": "NOT_COVERED"})
        # A missing bearer token must remain denied after restart (no cross-tenant/session leak).
        denied, _ = http(server.base, "GET", "/api/v1/apikeys", "not-a-real-token")
        check(denied in (401, 403), f"invalid tenant/session token crossed boundary: HTTP {denied}")
        result["tenant_isolation"] = {"invalid_token_status": denied}
        # The smoke lane intentionally does not claim deployment/benchmark/reservation
        # recovery: those require a real agent/provider fixture. Keep the report truthful
        # so the stage-two gate cannot be marked green by an API-key-only restart.
        result["status"] = ("PASS" if all(result["coverage"].values()) else "NOT_COVERED")
    finally:
        if fixture_report.get("owned_deployment_name") or fixture_report.get("owned_node_name"):
            try:
                result["cleanup_ok"] = replica_fixture.cleanup(server, cleanup_token, fixture_report, holder)
            except Exception as error:
                result["cleanup_ok"] = False
                result["cleanup_error"] = str(error)
            result["remaining_resources"] = fixture_report.get("remaining_resources", [])
        result["server_stopped"] = server.stop()
        if result.get("cleanup_ok") is False or not result["server_stopped"]:
            result["status"] = "FAIL_TEST"
        artifacts.write_json("server-restart-recovery-matrix.json", result)
        artifacts.scan()
    return result


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--server-bin", type=Path, default=ROOT / "bin/aiseed")
    parser.add_argument("--artifact-dir", type=Path)
    parser.add_argument("--victoria-bin-dir", type=Path,
                        help="directory containing executable victoria-metrics and victoria-logs")
    parser.add_argument("--agent-bin", type=Path)
    parser.add_argument("--runtime-fixture", action="store_true",
                        help="run the real Docker/agent deployment restart lane")
    parser.add_argument("--benchmark-fixture", action="store_true",
                        help="crash the server with running and queued benchmark work")
    parser.add_argument("--batch-fixture", action="store_true",
                        help="crash the server with a checkpointed Batch and a live agent")
    args = parser.parse_args()
    result = run(args)
    print(json.dumps(result, ensure_ascii=False, indent=2))
    return 1 if result["status"] == "FAIL_TEST" else 0


if __name__ == "__main__":
    raise SystemExit(main())
