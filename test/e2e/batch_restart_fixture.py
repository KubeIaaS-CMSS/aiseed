"""Checkpoint an actual Batch, crash the server, and inspect the recovered output."""
from __future__ import annotations

import json
import secrets
import time
import urllib.error
import urllib.request

from local_browser_fixture import http


def verify_batch_restart(server, session, key, model):
    quota_path = "/api/v1/tenant/quotas"
    dimension = "batch_benchmark_concurrency"
    result_count = 32

    def request(method, path, body=None, expected=200):
        status, result = http(server.base, method, path, session, body)
        if status != expected:
            raise AssertionError(f"{method} {path} returned {status}, expected {expected}")
        return result

    def quota(reserved, running):
        row = next(row for row in request("GET", quota_path)["items"] if row["dimension"] == dimension)
        if (row["limit"], row["reserved"], row["running"]) != (1, reserved, running):
            raise AssertionError(f"unexpected Batch quota: {row}")
        return row

    def v1(method, path, payload=None, content_type="application/json"):
        req = urllib.request.Request(server.base + path, method=method, data=payload,
            headers={"Authorization": "Bearer " + key, "Content-Type": content_type})
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        try:
            with opener.open(req, timeout=10) as response:
                if response.status != 200:
                    raise AssertionError(f"{method} {path} returned {response.status}")
                return response.read()
        except urllib.error.HTTPError as error:
            raise AssertionError(f"{method} {path} returned {error.code}") from error

    def wait_for_batch(predicate, seconds):
        deadline = time.monotonic() + seconds
        while True:
            state = json.loads(v1("GET", "/v1/batches/" + batch_id))
            if predicate(state):
                return state
            if state["status"] in {"completed", "failed", "expired", "cancelled"} or time.monotonic() >= deadline:
                raise AssertionError(f"Batch did not reach expected progress: {state['status']}, {state['request_counts']}")
            time.sleep(0.25)

    request("PUT", quota_path, {"dimension": dimension, "limit": 1})
    quota(0, 0)
    ids = {f"restart-{i:02d}" for i in range(result_count)}
    lines = "\n".join(json.dumps({
        "custom_id": custom_id, "method": "POST", "url": "/v1/chat/completions",
        "body": {"model": model, "messages": [{"role": "user", "content": custom_id}], "max_tokens": 8},
    }) for custom_id in sorted(ids)) + "\n"
    boundary = "aiseed-" + secrets.token_hex(16)
    form = (f'--{boundary}\r\nContent-Disposition: form-data; name="purpose"\r\n\r\nbatch\r\n'
            f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="restart.jsonl"\r\n'
            f'Content-Type: application/jsonl\r\n\r\n{lines}\r\n--{boundary}--\r\n').encode()
    file_id = json.loads(v1("POST", "/v1/files", form, f"multipart/form-data; boundary={boundary}"))["id"]
    batch_id = json.loads(v1("POST", "/v1/batches", json.dumps({
        "input_file_id": file_id, "endpoint": "/v1/chat/completions", "completion_window": "24h",
    }).encode()))["id"]
    before = wait_for_batch(lambda item: item["status"] == "in_progress" and
                            0 < item["request_counts"]["completed"] < result_count, 45)
    if before["request_counts"]["failed"] != 0:
        raise AssertionError("pre-crash Batch already has failed requests")
    before_quota = quota(0, 1)
    restart = server.restart(crash=True)
    done = wait_for_batch(lambda item: item["status"] == "completed", 90)
    counts = done["request_counts"]
    if (counts["total"], counts["completed"], counts["failed"]) != (result_count, result_count, 0):
        raise AssertionError(f"Batch did not recover all requests: {counts}")
    if done.get("in_progress_at") != before["in_progress_at"] or done.get("error_file_id"):
        raise AssertionError("Batch lost its original execution identity or produced an error file")
    output = v1("GET", "/v1/files/" + done["output_file_id"] + "/content")
    results = [json.loads(line) for line in output.splitlines() if line]
    if (len(results) != result_count or {row["custom_id"] for row in results} != ids or
            any(row.get("error") is not None or row["response"]["status_code"] != 200 for row in results)):
        raise AssertionError("recovered Batch output has duplicate, missing, or failed rows")
    after_quota = quota(0, 0)
    return {
        "state": "batch-checkpoint-recovery", "restart": restart, "batch_id": batch_id,
        "completed_before": before["request_counts"]["completed"], "unique_successful_results": len(results),
        "quota_before": before_quota, "quota_after": after_quota,
    }
