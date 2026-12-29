"""Verify that the real browser keeps each tenant's assistant conversation separate."""

from contextlib import ExitStack
import json
import secrets

from playwright.sync_api import expect

from assistant_fixture import AssistantEndpoint
from local_browser_fixture import ADMIN_PASSWORD, ROOT, digest
from platform_token_read_revoke import check
from tenant_switch_boundary import (
    API, CONFIGS, COOKIE, DENIED, LOCAL_ACCOUNTS, LOGIN, MEMBERS, ROLE, SWITCH, TENANTS, TIMEOUT_MS,
    create_second_tenant, get_json, login, matches, session_cookie, stage,
)

CONTRACT = "aiseed/assistant/tenant-switch-conversation-boundary"
ASK = API + "/ai/ask"
AVAILABLE = API + "/ai/available"


def save_backend(client, base, name, endpoint):
    response = client.post(base + CONFIGS, timeout=TIMEOUT_MS, data={
        "name": name, "source": "external", "preset": "custom", "is_default": True,
        "model": endpoint.model, "base_url": endpoint.base + "/v1", "api_key": endpoint.api_key,
    })
    check(response.status == 201 and set(response.json()) == {"id"}, "could not configure the tenant backend")
    rows = get_json(client, base, CONFIGS)["items"]
    check(len(rows) == 1 and rows[0]["id"] == response.json()["id"] and rows[0]["model"] == endpoint.model
          and rows[0]["source"] == "external" and "api_key" not in rows[0], "the backend did not persist privately")
    return rows[0]["id"]


def test_assistant_tenant_switch(play, browser, server, artifacts, report, marker, locale):
    base = server.base
    labels = json.loads((ROOT / "ui/src/i18n/locales" / locale / "ai.json").read_text())
    tenant_labels = json.loads((ROOT / "ui/src/i18n/locales" / locale / "tenant.json").read_text())
    panel_labels = labels["panel"]
    suffix = report["run_id"].rsplit("-", 1)[-1]
    question_a = f"Tenant A conversation {suffix}"
    question_b = f"Tenant B conversation {suffix}"
    held_question = f"Tenant A in-flight {suffix}"
    member_question = f"Tenant B member in-flight {suffix}"
    draft = f"Tenant A unsent draft {suffix}"
    report["upstream_fixture_sha256"] = digest(ROOT / "test/e2e/assistant_fixture.py")

    with ExitStack() as stack:
        context = browser.new_context(locale=report["locale"], timezone_id="UTC",
                                      viewport={"width": 1440, "height": 900})
        stack.callback(context.close)
        context.set_default_timeout(TIMEOUT_MS)
        context.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(locale) + ");")
        artifacts.remember(ADMIN_PASSWORD)
        page = context.new_page()
        login(page, base, context, artifacts, locale=locale)
        a = get_json(context.request, base, TENANTS)["active_tenant_id"]
        b = create_second_tenant(context.request, base, marker, artifacts)
        memberships = {row["tenant_id"]: row for row in get_json(context.request, base, TENANTS)["memberships"]}
        check(set(memberships) == {a, b} and all(row["role"] == ROLE for row in memberships.values()),
              "expected one account with access to both tenants")

        setup = play.request.new_context()
        stack.callback(setup.dispose)
        signed = setup.post(base + LOGIN, timeout=TIMEOUT_MS, data={"username": "admin", "password": ADMIN_PASSWORD})
        check(signed.status == 200, "independent setup login failed")
        artifacts.remember(signed.json()["token"])
        switched = setup.post(base + SWITCH, timeout=TIMEOUT_MS, data={"tenant_id": b})
        check(switched.status == 200 and switched.json()["tenant_id"] == b, "setup could not enter tenant B")
        artifacts.remember(switched.json()["token"])
        keys = ["e2e-upstream-" + secrets.token_hex(16) for _ in range(2)]
        for key in keys:
            artifacts.remember(key)
        endpoint_a = stack.enter_context(AssistantEndpoint(f"model-a-{suffix}", keys[0], slow_seconds=25,
                                                          direct_question=question_a, held_question=held_question))
        endpoint_b = stack.enter_context(AssistantEndpoint(f"model-b-{suffix}", keys[1], slow_seconds=25,
                                                          direct_question=question_b, held_question=member_question))
        config_a = save_backend(context.request, base, marker + "-a", endpoint_a)
        config_b = save_backend(setup, base, marker + "-b", endpoint_b)
        check(config_a != config_b, "the two tenants reused a configuration")
        report["evidence"].append({"layer": "configuration", "tenant_ids": [a, b], "configuration_ids": [config_a, config_b]})
        switch_tab = context.new_page()
        switch_tab.goto(base + "/models", wait_until="domcontentloaded", timeout=TIMEOUT_MS)

        def switch(target):
            old_cookie = session_cookie(context, artifacts)
            trigger = switch_tab.get_by_role("button", name=tenant_labels["switch"], exact=True)
            trigger.click()
            name = memberships[target]["name"]
            with switch_tab.expect_response(matches("POST", SWITCH), timeout=TIMEOUT_MS) as sent:
                switch_tab.get_by_role("menuitemradio", name=f"{name} ({ROLE})", exact=True).click()
            response = sent.value
            check(response.status == 200 and response.request.post_data_json == {"tenant_id": target},
                  "the browser sent the wrong tenant switch")
            expect(trigger).to_have_text(name)
            expect(page.get_by_role("button", name=tenant_labels["switch"], exact=True)).to_have_text(name)
            expect(page.get_by_role("dialog")).to_have_count(0)
            check(session_cookie(context, artifacts) != old_cookie
                  and get_json(context.request, base, TENANTS)["active_tenant_id"] == target,
                  "the new cookie did not select the target tenant")
            stale = play.request.new_context(extra_http_headers={"Cookie": f"{COOKIE}={old_cookie}"})
            try:
                denied = stale.get(base + AVAILABLE, timeout=TIMEOUT_MS)
                check(denied.status == 401 and denied.json() == DENIED, "stale session can still use the assistant")
            finally:
                stale.dispose()

        def open_assistant(endpoint):
            with page.expect_response(matches("GET", AVAILABLE), timeout=TIMEOUT_MS) as reading:
                page.get_by_role("button", name=labels["title"], exact=True).click()
            response = reading.value
            check(response.status == 200 and response.json()["available"] is True
                  and response.json()["backend_name"] == endpoint.model,
                  "the browser did not select the current tenant's backend")
            panel = page.get_by_role("dialog").last
            expect(panel.get_by_text(endpoint.model, exact=True)).to_be_visible()
            return panel

        def composer(panel):
            return panel.get_by_label(panel_labels["input"], exact=True)

        def send(panel, question):
            composer(panel).fill(question)
            with page.expect_response(matches("POST", ASK), timeout=TIMEOUT_MS) as asking:
                panel.get_by_role("button", name=panel_labels["send"], exact=True).click()
            response = asking.value
            data = response.request.post_data_json
            check(response.status == 200 and data.get("question") == question and not data.get("history"),
                  "fresh assistant request carried prior conversation history")
            expect(panel.get_by_text("External model answered: " + question, exact=True)).to_be_visible()
            stream = response.text()
            check("event: done\n" in stream and "event: error\n" not in stream, "assistant stream did not complete")

        def history(panel):
            panel.get_by_role("button", name=panel_labels["history"], exact=True).click()
            return panel.get_by_role("region", name=panel_labels["history"], exact=True)

        stage("assistant: save A's conversation and leave an unsent draft")
        panel = open_assistant(endpoint_a)
        send(panel, question_a)
        thread_a = history(panel)
        expect(thread_a.get_by_text(question_a, exact=True)).to_be_visible()
        composer(panel).fill(draft)
        switch(b)

        stage("assistant: B has an empty draft and history, and uses only B's upstream")
        panel = open_assistant(endpoint_b)
        expect(composer(panel)).to_have_value("")
        expect(history(panel).get_by_text(panel_labels["noThreads"], exact=True)).to_be_visible()
        panel.get_by_role("button", name=panel_labels["history"], exact=True).click()
        send(panel, question_b)
        expect(history(panel).get_by_text(question_b, exact=True)).to_be_visible()
        switch(a)

        stage("assistant: reopen A's persisted thread and start a held request")
        panel = open_assistant(endpoint_a)
        expect(composer(panel)).to_have_value("")
        thread_a = history(panel)
        expect(thread_a.get_by_text(question_b, exact=True)).to_have_count(0)
        thread_a.get_by_text(question_a, exact=True).click()
        expect(panel.get_by_text("External model answered: " + question_a, exact=True)).to_be_visible()
        panel.get_by_role("button", name=panel_labels["newThread"], exact=True).click()
        composer(panel).fill(held_question)
        panel.get_by_role("button", name=panel_labels["send"], exact=True).click()
        check(endpoint_a.wait_slow_started(10), "the in-flight request never reached tenant A's upstream")
        expect(panel.get_by_role("button", name=labels["stop"], exact=True)).to_be_visible()
        switch(b)
        endpoint_a.release_slow()
        check(endpoint_a.wait_aborted(10), "switching tenant did not cancel A's in-flight upstream request")

        stage("assistant: B retains only its own conversation after A was cancelled")
        panel = open_assistant(endpoint_b)
        expect(composer(panel)).to_have_value("")
        thread_b = history(panel)
        expect(thread_b.get_by_text(question_b, exact=True)).to_be_visible()
        expect(thread_b.get_by_role("listitem")).to_have_count(1)
        thread_b.get_by_text(question_b, exact=True).click()
        expect(panel.get_by_text("External model answered: " + question_b, exact=True)).to_be_visible()
        expect(panel.get_by_text(held_question, exact=True)).to_have_count(0)

        for endpoint, questions, kinds in ((endpoint_a, [question_a, held_question], ["direct", "slow"]),
                                           (endpoint_b, [question_b], ["direct"])):
            requests = endpoint.snapshot()["requests"]
            check([row["kind"] for row in requests] == kinds, "requests reached the wrong tenant's backend")
            for row, question in zip(requests, questions, strict=True):
                check(not row["errors"] and row["authorization"] == f"Bearer {endpoint.api_key}"
                      and [m["content"] for m in row["body"]["messages"] if m["role"] == "user"] == [question],
                      "a request carried a foreign credential or conversation")
        report["evidence"].extend([
            {"layer": "ui", "draft_cleared": True, "other_tenant_threads_hidden": True, "own_thread_reopened": True},
            {"layer": "request", "tenant_switches": 3, "new_requests_carry_no_history": True, "old_cookie_status": 401},
            {"layer": "upstream", "separate_models_and_credentials": True, "aborted_on_switch": True},
        ])

        stage("assistant: revoke an independent member with an active response")
        username = marker + "-assistant-member"
        password = "Assistant fixture " + secrets.token_urlsafe(24)
        artifacts.remember(password)
        created = setup.post(base + LOCAL_ACCOUNTS, timeout=TIMEOUT_MS,
                             data={"username": username, "password": password, "role": "tenant_operator"})
        check(created.status == 201, f"assistant member creation returned {created.status}")
        member_id = created.json()["user_id"]
        member = browser.new_context(locale=report["locale"], timezone_id="UTC", viewport={"width": 1440, "height": 900})
        stack.callback(member.close)
        member.set_default_timeout(TIMEOUT_MS)
        member_page = member.new_page()
        login(member_page, base, member, artifacts, username=username, password=password,
              tenant=memberships[b]["slug"], locale=locale)
        check(get_json(member.request, base, TENANTS)["active_tenant_id"] == b,
              "independent member did not authenticate in tenant B")
        member_page.get_by_role("button", name=labels["title"], exact=True).click()
        member_panel = member_page.get_by_role("dialog").last
        expect(member_panel.get_by_text(endpoint_b.model, exact=True)).to_be_visible()
        composer(member_panel).fill(member_question)
        member_panel.get_by_role("button", name=panel_labels["send"], exact=True).click()
        check(endpoint_b.wait_slow_started(10), "the member's question never reached the tenant upstream")
        stopping = member_panel.get_by_role("button", name=labels["stop"], exact=True)
        expect(stopping).to_be_visible()
        locked = setup.patch(base + MEMBERS + "/" + str(member_id), timeout=TIMEOUT_MS, data={"status": "locked"})
        check(locked.status == 200, f"member lock returned {locked.status}")
        expect(stopping).to_have_count(0, timeout=5000)
        endpoint_b.release_slow()
        check(endpoint_b.wait_aborted(10), "locking the member did not close the upstream connection")
        refused = member.request.get(base + AVAILABLE, timeout=TIMEOUT_MS)
        check(refused.status == 401 and refused.json() == DENIED, "a locked member can still call the assistant")
        check(get_json(setup, base, AVAILABLE)["backend_name"] == endpoint_b.model,
              "locking one member invalidated the unaffected administrator")
        report["evidence"].append({"layer": "member-revocation", "member_user_id": member_id,
                                   "stream_closed_within_ms": 5000, "upstream_aborted": True,
                                   "old_cookie_status": refused.status, "administrator_still_authorized": True})
