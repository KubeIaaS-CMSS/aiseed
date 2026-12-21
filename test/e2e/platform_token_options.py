#!/usr/bin/env python3
"""Platform token scope × expiry options on isolated real server/SQLite + Chrome.

E2E standard: test/e2e/browser-e2e-testing-standard.md
Run: make test-e2e-platform-token-options (all twelve representative cases, English).
Use E2E_LOCALE=zh; E2E_TOKEN_CASE=all_write-30 selects one independent case.
After build: python3 test/e2e/platform_token_options.py --case all_write-30 --locale en
Optional --server-bin/--artifact-dir; artifacts default to secrets/e2e/<runId>.
No GPU, existing server, management mock or wall-clock expiry waiting. Future
expiry persistence and currently-valid authorization are covered; actual expiry
boundaries remain missing. Secrets are excluded at capture time and scanned.
Owned server is stopped; private DB is retained for diagnosis for seven days.
"""
from __future__ import annotations

import argparse
from datetime import datetime, timedelta, timezone
from email.utils import parsedate_to_datetime
import json
import math
import os
from pathlib import Path
import re
import subprocess
import sys
import traceback
from urllib.parse import urlsplit
import uuid

from playwright.sync_api import expect, sync_playwright
from local_browser_fixture import Artifacts, LocalServer, ROOT, digest, http
from platform_token_read_revoke import (
    BROWSER_TIMEZONE, ITEM_FIELDS, TOKEN_PATH, button, calendar_deadline, check,
    check_platform_persisted, collection, current_calendar_date, platform_tokens, strings, wire_deadline,
)

CASES = {
    # A zero offset selects no expiry; positive offsets are representative dates, not UI options.
    "read-0": ("read", 0),
    "read-30": ("read", 30),
    "read-90": ("read", 90),
    "read-365": ("read", 365),
    "reversible_write-0": ("reversible_write", 0),
    "reversible_write-30": ("reversible_write", 30),
    "reversible_write-90": ("reversible_write", 90),
    "reversible_write-365": ("reversible_write", 365),
    "all_write-0": ("all_write", 0),
    "all_write-30": ("all_write", 30),
    "all_write-90": ("all_write", 90),
    "all_write-365": ("all_write", 365),
}


def priority_classes(response):
    # This endpoint returns class bounds and policies, rather than a List total.
    check(response.status == 200, f"priority classes HTTP {response.status}")
    body = response.json()
    check(isinstance(body, dict) and set(body) == {
        "items", "min_value", "max_value", "policies", "default_policy", "ceiling_policies",
    }, "unexpected priority classes envelope")
    check(type(body["min_value"]) is int and type(body["max_value"]) is int
          and body["min_value"] <= body["max_value"], "invalid priority bounds")
    policies, ceiling = body["policies"], body["ceiling_policies"]
    check(isinstance(policies, list) and policies and all(isinstance(v, str) for v in policies)
          and body["default_policy"] in policies, "invalid priority policies")
    check(isinstance(ceiling, list) and all(v in policies for v in ceiling), "invalid ceiling policies")
    items = body["items"]
    check(isinstance(items, list), "priority classes items must be a list")
    fields = {"name", "display_name", "description", "value", "builtin", "default", "deletable", "created_at"}
    for item in items:
        check(isinstance(item, dict) and set(item) == fields, "unexpected priority class fields")
        check(all(isinstance(item[k], str) for k in ("name", "display_name", "description", "created_at"))
              and bool(item["name"]), "invalid priority class identity")
        check(type(item["value"]) is int and body["min_value"] <= item["value"] <= body["max_value"],
              "priority class outside bounds")
        check(all(type(item[k]) is bool for k in ("builtin", "default", "deletable")), "invalid priority flags")
    check(len({item["name"] for item in items}) == len(items), "duplicate priority classes")
    return items


def select_expiry(page, dialog, expiry, day):
    group = dialog.get_by_role("radiogroup", name=expiry["label"], exact=True)
    on_date = group.get_by_role("radio", name=expiry["onDate"], exact=True)
    never = group.get_by_role("radio", name=expiry["noExpiry"], exact=True)
    date = dialog.get_by_label(expiry["date"], exact=True)
    expect(on_date).to_be_checked()
    for _ in range(12):
        page.keyboard.press("Tab")
        if on_date.evaluate("el => el === document.activeElement"):
            break
    expect(on_date).to_be_focused()
    page.keyboard.press("ArrowRight")
    expect(never).to_be_checked()
    expect(never).to_be_focused()
    expect(date).to_have_count(0)
    if day is None:
        return
    page.keyboard.press("ArrowLeft")
    expect(on_date).to_be_checked()
    page.keyboard.press("Tab")
    expect(date).to_be_focused()
    date.fill(day.isoformat())
    expect(date).to_have_value(day.isoformat())


def exercise_create_dialog(page, create, k, platform, mutations, report):
    """Create dialog identity, layout, focus, and dismissals. No token write."""
    from dialog_checks import (
        assert_dialog_shell, assert_nested_dismissals, cancel_button, close_button, escape, mask)

    title = platform["createTitle"]
    parent = page.get_by_role("heading", name=k["title"], exact=True)

    def open_dialog():
        create.click()
        dialog = page.get_by_role("dialog", name=title, exact=True)
        expect(dialog).to_be_visible()
        return dialog

    dialog = open_dialog()
    assert_dialog_shell(page, dialog, dialog.get_by_label(k["table"]["name"], exact=True),
                        button(dialog, k["actions"]["create"]))
    dialog = assert_nested_dismissals(
        dialog, parent, open_dialog,
        [("cancel", cancel_button(k["actions"]["cancel"])), ("escape", escape),
         ("close", close_button), ("mask", mask)],
        lambda: len(mutations), create)
    check(not mutations, "create dialog dismissal sent a token write")
    report["evidence"].append({"layer": "ui", "create_dialog": title,
        "dismissals": ["cancel", "escape", "close", "mask"], "write_requests": 0})
    return dialog


def exercise_server_constraints(page, server, report):
    """7.4: the constraints around a credential, each rejected by the server it is sent to.

    Every case posts a real token request and reads the refusal the product defines, then re-reads the
    list to prove the refusal did not half-write anything. Validation is a byte contract, so the
    name cases are chosen by byte length rather than character count - a name the UI would accept as
    short can still be too long once its characters are encoded.
    """
    listed = page.request.get(server.base + TOKEN_PATH)
    before = {item["id"] for item in platform_tokens(listed)}
    policy = listed.json()["expiry_policy"]
    above_maximum = datetime.fromisoformat(policy["max_inclusive"]) + timedelta(days=1)
    cases = [
        ("name-too-long", {"name": "n" * 129}, "NAME"),
        ("name-whitespace-only", {"name": "   "}, "NAME"),
        ("scope-unknown", {"scope": "admin"}, "SCOPE"),
        ("expiry-past", {"expires_at": policy["min_exclusive"]}, "EXPIRY"),
        ("expiry-above-maximum", {"expires_at": wire_deadline(above_maximum)}, "EXPIRY"),
    ]
    refusals = []
    for label, overrides, field in cases:
        answer = page.request.post(server.base + TOKEN_PATH, data={"name": "e2e-invalid", "scope": "read", **overrides})
        check(answer.status == 400, f"{label} was not refused: HTTP {answer.status}")
        payload = answer.json()
        code = f"PLATFORM_TOKEN_{field}_INVALID"
        check(payload.get("code") == code, f"{label}: expected {code}, got {payload}")
        refusals.append({"case": label, "status": answer.status, "code": code, "field": field.lower()})
    after = {item["id"] for item in platform_tokens(page.request.get(server.base + TOKEN_PATH))}
    check(after == before, f"a refused create still wrote a token: {before} -> {after}")
    report["server_constraints"] = refusals


def exercise_token_field_inventory(dialog, k, platform, mutations, today):
    before = len(mutations)
    name_label = k["table"]["name"]
    scope_label = platform["scope"]
    expiry = k["expiry"]
    name = dialog.get_by_label(name_label, exact=True)
    expect(name).to_have_value("")
    expect(name).to_have_attribute("placeholder", platform["namePlaceholder"])
    expect(name).to_have_attribute("aria-required", "true")
    check(name.get_attribute("maxlength") is None, "name field exposes a control range")
    required = dialog.locator("label.ant-form-item-required")
    expect(required).to_have_count(1)
    expect(required).to_have_text(name_label)
    read = dialog.get_by_role("radio", name=platform["scopes"]["read"], exact=True)
    writes = [dialog.get_by_role("radio", name=platform["scopes"][scope], exact=True)
              for scope in ("reversible_write", "all_write")]
    expect(dialog.get_by_role("radio")).to_have_count(5)
    expect(read).to_be_checked()
    for write in writes:
        expect(write).not_to_be_checked()
    expect(read).not_to_have_attribute("aria-required", "true")
    expect(dialog.get_by_text(scope_label, exact=True)).to_be_visible()
    group = dialog.get_by_role("radiogroup", name=expiry["label"], exact=True)
    expect(group.get_by_role("radio")).to_have_text([expiry["onDate"], expiry["noExpiry"]])
    expect(group.get_by_role("radio", name=expiry["onDate"], exact=True)).to_be_checked()
    date = dialog.get_by_label(expiry["date"], exact=True)
    expect(date).to_have_attribute("type", "date")
    expect(date).to_have_attribute("min", today.isoformat())
    expect(date).to_have_attribute("aria-required", "true")
    expect(date).to_have_value(today.isoformat())
    expect(dialog.locator(".ant-form-item")).to_have_count(3)
    expect(dialog.locator(".ant-form-item-hidden")).to_have_count(0)
    check(len(mutations) == before, "reading the create fields sent a token write")
    return {
        "fields": [
            {"label": name_label, "type": "textbox", "required": True, "value": "", "unit": None, "range": None},
            {"label": scope_label, "type": "radio", "required": False, "value": "read", "options": ["read", "reversible_write", "all_write"]},
            {"label": expiry["label"], "type": "radio", "value": "date", "options": ["date", "none"]},
            {"label": expiry["date"], "type": "date", "required": True, "value": today.isoformat()},
        ],
        "hidden": 0,
        "writes": 0,
    }


def exercise_required_name(dialog, k, mutations):
    """The name field rejects an empty name and a whitespace-only name."""
    label = k["table"]["name"]
    message = k["create"]["nameRequired"]
    required = dialog.locator("label.ant-form-item-required")
    expect(required).to_have_count(1)
    expect(required).to_have_text(label)
    name = dialog.get_by_label(label, exact=True)
    expect(name).to_have_attribute("aria-required", "true")
    expect(name).to_have_value("")
    submit = button(dialog, k["actions"]["create"])
    before = list(mutations)

    def reject(value):
        if value:
            name.fill(value)
        submit.click()
        expect(name).to_have_attribute("aria-invalid", "true")
        described = (name.get_attribute("aria-describedby") or "").split()
        help_id = next((part for part in described if part.endswith("_help")), "")
        check(bool(help_id), "name error is not associated with the field")
        expect(dialog.locator("[id='" + help_id + "'] .ant-form-item-explain-error")).to_have_text(message)

    reject("")
    reject("   ")
    expect(name).to_have_value("   ")
    check(mutations == before, "empty or whitespace name sent a token write")
    return {"required_fields": [label], "empty": "", "whitespace": "   ",
            "field_error": message, "writes": 0}


def exercise_minimal_token(page, context, server, artifacts, dialog, k, platform, report):
    """Submit only the required name. Scope and expiry stay on their defaults."""
    min_name = f"e2e-{report['run_id']}-min"
    dialog.get_by_label(k["table"]["name"], exact=True).fill(min_name)
    expect(dialog.get_by_role("radio", name=platform["scopes"]["read"], exact=True)).to_be_checked()
    today = current_calendar_date(page.request.get(server.base + TOKEN_PATH))
    date = dialog.get_by_label(k["expiry"]["date"], exact=True)
    expect(date).to_have_value(today.isoformat())
    deadline = calendar_deadline(today)
    body = {"name": min_name, "scope": "read", "expires_at": wire_deadline(deadline)}
    artifacts.stop_trace(context)
    report["sensitive_phase"] = True
    with page.expect_response(lambda r: urlsplit(r.url).path == TOKEN_PATH and r.request.method == "POST") as created:
        button(dialog, k["actions"]["create"]).click()
    response = created.value
    check(response.status == 201 and response.request.method == "POST" and urlsplit(response.url).path == TOKEN_PATH
          and not urlsplit(response.url).query, "minimal create request differs")
    check(response.request.post_data_json == body, "minimal create body differs")
    payload = response.json()
    check(set(payload) == {"token", "item"}, "minimal creation envelope differs")
    secret, item = payload["token"], payload["item"]
    artifacts.remember(secret)
    check(set(item) == ITEM_FIELDS and item["name"] == min_name and item["scope"] == "read" and datetime.fromisoformat(item["expires_at"]) == deadline,
          "minimal item differs")
    secret_dialog = page.get_by_role("dialog", name=k["secret"]["title"], exact=True)
    expect(secret_dialog).to_be_visible()
    button(secret_dialog, k["secret"]["saved"]).click()
    expect(secret_dialog).not_to_be_visible()
    page.wait_for_function("secret => !document.documentElement.outerHTML.includes(secret)", arg=secret)
    report["sensitive_phase"] = False
    artifacts.start_trace(context)
    page.reload()
    row = page.get_by_role("row").filter(has_text=min_name)
    expect(row).to_have_count(1)
    expect(row).to_contain_text(item["prefix"])
    expect(row).to_contain_text(platform["scopes"]["read"])
    rendered_expiry = deadline.strftime("%Y-%m-%d %H:%M")
    expect(row).to_contain_text(rendered_expiry)
    stored = check_platform_persisted(page.request.get(server.base + TOKEN_PATH), item)
    check(secret not in page.content() and secret not in json.dumps(stored), "minimal secret leaked")
    button(row, platform["revoke"]).click()
    popup = page.get_by_role("dialog").filter(has_text=platform["revokeConfirm"].replace("{{name}}", min_name))
    delete_path = f"{TOKEN_PATH}/{item['id']}"
    with page.expect_response(lambda r: urlsplit(r.url).path == delete_path and r.request.method == "DELETE") as deleted:
        button(popup, platform["revoke"]).click()
    check(deleted.value.status == 204, "minimal revoke failed")
    expect(row).to_have_count(0)
    check(platform_tokens(page.request.get(server.base + TOKEN_PATH)) == [], "minimal token remained")
    report["minimal_create"] = {"method": "POST", "path": TOKEN_PATH, "body": body, "status": 201,
        "list": [min_name, item["prefix"], "read", rendered_expiry],
        "stored": {"name": item["name"], "scope": item["scope"], "expires_at": item["expires_at"], "fields": sorted(ITEM_FIELDS)},
        "delete_path": delete_path}
    button(page, platform["create"]).click()
    reopened = page.get_by_role("dialog", name=platform["createTitle"], exact=True)
    expect(reopened).to_be_visible()
    return reopened




def exercise_column_preferences(page, common, k, report, table_id="api-keys"):
    """11.1-11.3: the column layout is a local preference, so every step is read back twice - from the
    rendered layout and from a reload that has to rebuild it out of storage."""
    labels = common["resourceTable"]
    card = page.locator(".ant-card").filter(has=page.get_by_text(k["gateway"]["title"], exact=True))
    table = card.locator(".resource-table")

    def widths():
        return [column.evaluate("el => getComputedStyle(el).width") for column in table.locator("thead th").all()]

    def headers():
        return [th.inner_text().strip() for th in table.locator("thead th").all()]

    def resize(name):
        return table.get_by_role("separator", name=labels["resizeColumn"].replace("{{name}}", name))

    def stored():
        # The key carries a schema generation suffix, so it is found by its table id rather than assumed.
        raw = page.evaluate(
            "([id]) => { const hits = Object.keys(localStorage).filter(k => k.includes(id)); "
            "return hits.length === 1 ? localStorage.getItem(hits[0]) : null; }", [table_id])
        return json.loads(raw) if raw else None

    # 11.1: a keyboard resize moves that one column and leaves the rest alone, it cannot go below the
    # column's minimum however many times it is pressed, and the width survives a reload.
    columns = k["table"]
    prefix, status = columns["prefix"], columns["status"]
    before = widths()
    handle = resize(prefix)
    expect(handle).to_have_count(1)
    start = int(handle.get_attribute("aria-valuenow"))
    handle.focus()
    handle.press("ArrowRight")
    handle.press("ArrowRight")
    widened = int(handle.get_attribute("aria-valuenow"))
    check(widened == start + 32,
          f"two ArrowRight presses did not widen the column by two steps: {start} -> {widened}")
    after = widths()
    moved = [i for i, (a, b) in enumerate(zip(before, after)) if a != b]
    check(len(moved) == 1, f"resizing one column changed {len(moved)} columns: {list(zip(before, after))}")
    for _ in range(40):
        handle.press("ArrowLeft")
    floored = int(handle.get_attribute("aria-valuenow"))
    check(floored > 0 and floored <= start, f"the column did not stop at a positive minimum: {floored}")
    stored_widths = (stored() or {}).get("widths") or {}
    keys = [key for key in stored_widths if str(stored_widths[key]) == str(floored)]
    check(bool(keys), f"the floored width was not written to the preference: {stored_widths}")
    page.reload()
    expect(table.locator("thead th").first).to_be_visible()
    check(int(resize(prefix).get_attribute("aria-valuenow")) == floored,
          "the column width was not restored after a reload")
    report["column_resize"] = {"column": prefix, "start": start, "widened": widened,
                               "widths_changed": len(moved), "floored": floored, "restored": floored}

    # 11.2: hiding, showing and resetting, each read from the rendered header row and then from a reload.
    # 11.3: the name and actions columns are locked - the drawer renders them as checked, disabled
    # checkboxes and as locked rows with no drag handle, so they cannot be hidden or moved.
    card.get_by_role("button", name=labels["settings"], exact=True).click()
    drawer = page.get_by_role("dialog", name=labels["settings"], exact=True)
    expect(drawer).to_be_visible()
    locked = drawer.get_by_role("checkbox", name=columns["name"], exact=True)
    expect(locked).to_have_count(1)
    expect(locked).to_be_disabled()
    expect(locked).to_be_checked()
    actions = drawer.get_by_role("checkbox", name=labels["actions"], exact=True)
    expect(actions).to_have_count(1)
    expect(actions).to_be_disabled()
    locked_handles = drawer.get_by_role("button", name=labels["dragColumn"].replace("{{name}}", columns["name"]))
    expect(locked_handles).to_have_count(0)
    visible_before = headers()
    check(status in " ".join(visible_before), f"the status column was not shown to begin with: {visible_before}")
    box = drawer.get_by_role("checkbox", name=status, exact=True)
    box.click()
    expect(box).not_to_be_checked()
    page.keyboard.press("Escape")
    expect(drawer).not_to_be_visible()
    hidden = headers()
    check(status not in " ".join(hidden), f"the status column was still shown after being hidden: {hidden}")
    page.reload()
    expect(table.locator("thead th").first).to_be_visible()
    check(status not in " ".join(headers()), "the hidden column came back after a reload")
    # Showing it again restores the column and the reset button restores every earlier choice.
    card.get_by_role("button", name=labels["settings"], exact=True).click()
    expect(drawer).to_be_visible()
    drawer.get_by_role("checkbox", name=status, exact=True).check()
    drawer.get_by_role("button", name=labels["reset"], exact=True).click()
    page.keyboard.press("Escape")
    expect(drawer).not_to_be_visible()
    restored = headers()
    check(restored == visible_before, f"the reset did not restore the default header row: {restored}")
    page.reload()
    expect(table.locator("thead th").first).to_be_visible()
    check(headers() == visible_before, "the reset layout was not restored after a reload")
    report["column_show_hide_reset"] = {"hidden": status, "visible_before": visible_before,
                                        "locked": [columns["name"], labels["actions"]],
                                        "reset_restored": True}


def exercise_sorting_and_pagination(page, server, k, platform, common, report):
    """10.4: every sortable column proves both directions on the rendered rows, equal values keep their
    relative order in both directions, and the collection is sorted before it is cut into pages.

    Every assertion reads the rendered first cell of each row, never the header's arrow, so a table
    that draws a sorting indicator without moving a row cannot pass. The rows are real tokens created
    through the product's own POST. A sortable column only proves stability when some of its values tie,
    so the rows are built to tie: the scope alternates between the two values and the expiry stays at
    its default on every row. The unsorted order is the server's own order (id descending), so both the
    reversal and the equal-value assertions are measured against the contract rather than against the
    order this test happened to create the rows in.
    """
    labels = k["table"]
    check(platform_tokens(page.request.get(server.base + TOKEN_PATH)) == [],
          "the sorting rows must start from an empty token list")
    total = 21
    made = []
    for index in range(total):
        body = {"name": f"e2e-{report['run_id']}-sort-{index:02d}",
                "scope": "read" if index % 2 == 0 else "write"}
        answer = page.request.post(server.base + TOKEN_PATH, data=body)
        check(answer.status == 201, f"sorting row {index} was not created: HTTP {answer.status}")
        made.append({**body, "id": answer.json()["item"]["id"]})
    stored = platform_tokens(page.request.get(server.base + TOKEN_PATH))
    check(len(stored) == total, f"the sorting rows were not all stored: {len(stored)} of {total}")
    check(sorted(row["name"] for row in stored) == sorted(row["name"] for row in made),
          "the stored rows differ from the created rows")
    unsorted = [row["name"] for row in stored]
    scope_of_value = {row["name"]: row["scope"] for row in stored}
    page.reload()
    card = page.locator(".ant-card").filter(has=page.get_by_text(platform["title"], exact=True))
    table = card.locator(".resource-table")
    rows = table.locator("tbody tr[data-row-key]")
    # The card's table is a ResourceTable; its footer is DataTablePagination
    # (components/ui/data-table.tsx:657+), whose size changer is a Select named by
    # labels.rowsPerPage and whose position is a "Page X of N" summary.
    size_control = table.get_by_role(
        "combobox", name=common["resourceTable"]["rowsPerPage"], exact=True)
    expect(size_control).to_have_count(1)

    def names():
        return [row.locator("td").first.inner_text().strip() for row in rows.all()]

    resource = common["resourceTable"]
    page_summary = re.compile("^" + re.escape(resource["pageSummary"])
                              .replace(re.escape("{{current}}"), r"(\d+)")
                              .replace(re.escape("{{count}}"), r"(\d+)") + "$")

    def active_page():
        text = table.get_by_text(page_summary).first.inner_text().strip()
        matched = page_summary.match(text)
        return matched.group(1) if matched else None

    def page_count():
        text = table.get_by_text(page_summary).first.inner_text().strip()
        matched = page_summary.match(text)
        return int(matched.group(2)) if matched else 0

    def expect_total(count):
        expect(table.get_by_text(resource["total"].replace("{{count}}", str(count)), exact=True)).to_be_visible()

    def sort_by(header):
        current = header.get_attribute("aria-sort")
        action, direction = {
            None: ("sortAscending", "ascending"),
            "ascending": ("sortDescending", "descending"),
            "descending": ("sortReset", None),
        }[current]
        header.get_by_role("button").click()
        page.get_by_role("menuitemradio" if direction else "menuitem", name=resource[action], exact=True).click()
        if direction is None:
            expect(header).not_to_have_attribute("aria-sort", re.compile(".+"))
        else:
            expect(header).to_have_attribute("aria-sort", direction)

    def choose_page_size(size):
        # The options are the bare numbers of PAGE_SIZE_OPTIONS, so the label is exact.
        size_control.click()
        option = page.get_by_role("option", name=str(size), exact=True)
        option.click()
        expect(size_control).to_have_text(str(size))

    def turn_page(action, current, count):
        button(table, resource[action]).click()
        expect(table.get_by_text(resource["pageSummary"].replace("{{current}}", str(current))
                                 .replace("{{count}}", str(count)), exact=True)).to_be_visible()

    def tie_groups(sequence):
        keys, groups = [], []
        for row_name in sequence:
            value = scope_of_value[row_name]
            if not keys or keys[-1] != value:
                keys.append(value)
                groups.append([])
            groups[-1].append(row_name)
        return keys, groups

    expect_total(total)
    choose_page_size(100)
    check(len(names()) == total, f"the largest page size did not show every row: {len(names())}")
    check(names() == unsorted, f"the unsorted order is not the server order: {names()} vs {unsorted}")
    evidence = {"layer": "ui", "rows_created": total, "unsorted_order": unsorted, "sort_columns": {}}

    # 10.4 a: the name column. Ascending must be a true ordering of the rendered names and descending
    # must be that list reversed, which an arrow-only change cannot satisfy.
    name_header = table.locator("thead th").nth(0)
    expect(name_header).to_have_text(labels["name"])
    sort_by(name_header)
    check(name_header.get_attribute("aria-sort") == "ascending",
          f"the name header did not report ascending: {name_header.get_attribute('aria-sort')}")
    ascending = names()
    check(ascending == sorted(unsorted), f"name ascending is not the sorted order: {ascending}")
    check(ascending != unsorted, "name ascending did not reorder the rows")
    sort_by(name_header)
    check(name_header.get_attribute("aria-sort") == "descending",
          f"the name header did not report descending: {name_header.get_attribute('aria-sort')}")
    descending = names()
    check(descending == list(reversed(ascending)),
          f"name descending is not the exact reverse of ascending: {descending}")
    sort_by(name_header)
    check(name_header.get_attribute("aria-sort") is None,
          f"the name header did not clear its sort: {name_header.get_attribute('aria-sort')}")
    check(names() == unsorted, f"clearing the name sort did not restore the server order: {names()}")
    evidence["sort_columns"]["name"] = {"ascending": ascending, "descending": descending,
                                        "cleared_back_to": unsorted}

    # 10.4 b: the scope column has only two values, so half the rows tie. Both directions have to
    # reverse the value groups, and the rows inside a group have to keep exactly the relative order
    # they have in the unsorted list. A sort that also shuffled equal rows fails here.
    scope_header = table.locator("thead th").nth(2)
    expect(scope_header).to_have_text(platform["scope"])
    sort_by(scope_header)
    scope_ascending = names()
    ascending_keys, ascending_groups = tie_groups(scope_ascending)
    check(len(ascending_keys) == 2,
          f"the scope column did not group its two values: {ascending_keys} over {scope_ascending}")
    check(ascending_keys == sorted(ascending_keys),
          f"scope ascending is not ordered by the scope value: {ascending_keys}")
    check(len(ascending_groups[0]) + len(ascending_groups[1]) == total,
          "a row went missing while sorting by scope")
    sort_by(scope_header)
    scope_descending = names()
    descending_keys, descending_groups = tie_groups(scope_descending)
    check(descending_keys == list(reversed(ascending_keys)),
          f"scope descending did not reverse the value groups: {descending_keys} vs {ascending_keys}")
    # The unsorted list is the server's own order and interleaves the two scope values, so it has no
    # value runs to compare group-for-group. What it does define is the relative order of the rows that
    # tie, which each sorted direction has to reproduce exactly.
    for direction, groups in [("ascending", ascending_groups), ("descending", descending_groups)]:
        for group in groups:
            expected = [row_name for row_name in unsorted if scope_of_value[row_name] == scope_of_value[group[0]]]
            check(group == expected,
                  f"the equal-valued {scope_of_value[group[0]]} rows changed their relative order when "
                  f"sorted {direction}: {group} vs {expected}")
    def group_by_value(sequence):
        keys, groups = tie_groups(sequence)
        return {scope_of_value[group[0]]: group for key, group in zip(keys, groups)}

    ascending_by_value = group_by_value(scope_ascending)
    descending_by_value = group_by_value(scope_descending)
    check(sorted(ascending_by_value) == sorted(descending_by_value) == sorted(set(scope_of_value.values())),
          f"the two directions did not cover both scope values: "
          f"{sorted(ascending_by_value)} vs {sorted(descending_by_value)}")
    for value, group in ascending_by_value.items():
        check(descending_by_value[value] == group,
              f"the equal-valued {value} rows changed their relative order between the two directions: "
              f"{group} vs {descending_by_value[value]}")
    sort_by(scope_header)
    check(names() == unsorted, f"clearing the scope sort did not restore the server order: {names()}")
    evidence["sort_columns"]["scope"] = {"ascending": scope_ascending, "descending": scope_descending,
                                         "equal_value_groups": ascending_groups,
                                         "equal_value_order_preserved_in_both_directions": True}

    # 10.4 b, a second column where every value is equal: the expiry column is left at its default on
    # every row, so the whole list is one tie group. Both directions have to leave the unsorted order
    # untouched, which is the strictest form of a stable sort over equal keys.
    expiry_header = table.locator("thead th").nth(4)
    expect(expiry_header).to_have_text(platform["expiresAt"])
    rendered_expiry = {row.locator("td").nth(4).inner_text().strip() for row in rows.all()}
    check(rendered_expiry == {platform["noExpiry"]},
          f"the expiry column is not one equal value, so it cannot prove stability: {rendered_expiry}")
    sort_by(expiry_header)
    expiry_ascending = names()
    sort_by(expiry_header)
    expiry_descending = names()
    check(expiry_ascending == unsorted and expiry_descending == unsorted,
          f"a column whose values all tie did not keep the unsorted order: "
          f"{expiry_ascending} vs {expiry_descending}")
    sort_by(expiry_header)
    evidence["sort_columns"]["expires_at"] = {"all_values_equal": platform["noExpiry"],
                                              "ascending": expiry_ascending,
                                              "descending": expiry_descending}

    # 10.4 a, second column with distinct values: created_at also has to reverse exactly, which shows
    # the reversal on a column whose comparator is not the one the name column uses.
    created_header = table.locator("thead th").nth(5)
    expect(created_header).to_have_text(labels["createdAt"])
    sort_by(created_header)
    created_ascending = names()
    sort_by(created_header)
    created_descending = names()
    check(created_descending == list(reversed(created_ascending)),
          f"created_at descending is not the exact reverse of ascending: {created_descending}")
    check(sorted(created_descending) == sorted(unsorted), "created_at sorting lost or duplicated a row")
    check(created_descending != created_ascending, "created_at sorting did not change the row order")
    sort_by(created_header)
    check(names() == unsorted, f"clearing the created_at sort did not restore the server order: {names()}")
    evidence["sort_columns"]["created_at"] = {"ascending": created_ascending,
                                              "descending": created_descending}

    # 10.4 c: the sort has to cover the whole collection before the rows are cut into pages. The
    # direction is chosen so that this cannot pass by accident: the server returns the rows
    # newest-first, which is the reverse of the ascending name order, so a table that cut its rows
    # into pages first and sorted only the page afterwards would show the ten largest names on page
    # one instead of the ten smallest. Page one is therefore required to start with the smallest name
    # in the whole collection - the row the server returned last - and the last page to hold the
    # largest one.
    check(names() == unsorted,
          f"the table was not back in its unsorted order before the pagination check: {names()}")
    sort_by(name_header)
    check(name_header.get_attribute("aria-sort") == "ascending",
          "the name sort was not ascending for the pagination check")
    full_ascending = names()
    check(full_ascending == sorted(unsorted),
          f"the fully sorted list is not the ascending order: {full_ascending}")
    check(full_ascending != unsorted,
          "the ascending order is identical to the server order, so this check cannot prove ordering")
    choose_page_size(10)
    check(len(names()) == 10, f"ten rows per page did not cut the list: {len(names())}")
    check(page_count() == 3,
          f"a {len(unsorted)} row list at ten per page does not report three pages: {page_count()}")
    first_page = names()
    check(first_page == full_ascending[:10],
          f"page one is not the first ten rows of the sorted collection: {first_page}")
    check(first_page[0] == min(unsorted),
          f"page one does not start with the collection-wide smallest name: "
          f"{first_page[0]} vs {min(unsorted)}")
    check(first_page[0] == unsorted[-1],
          f"page one does not start with the row the server returned last, so the collection was not "
          f"sorted before it was paginated: {first_page[0]} vs {unsorted[-1]}")
    turn_page("nextPage", 2, 3)
    second_page = names()
    check(second_page == full_ascending[10:20],
          f"page two is not the middle of the sorted collection: {second_page}")
    turn_page("nextPage", 3, 3)
    third_page = names()
    check(third_page == full_ascending[20:],
          f"the last page is not the tail of the sorted collection: {third_page}")
    check(third_page[0] == max(unsorted),
          f"the last page does not hold the collection-wide largest name: "
          f"{third_page[0]} vs {max(unsorted)}")
    collected = first_page + second_page + third_page
    check(collected == full_ascending and len(set(collected)) == total,
          f"the three pages do not reassemble the sorted collection: {collected}")
    check(collected != unsorted,
          "the paginated collection is still in server order, so sorting did not reach every page")
    evidence["pagination"] = {"page_size": 10, "pages": 3, "page_one": first_page,
                              "page_three": third_page,
                              "sort_direction": "ascending, the reverse of the server order",
                              "page_one_first_row_is_collection_minimum": first_page[0] == min(unsorted),
                              "last_page_row_is_collection_maximum": third_page[0] == max(unsorted)}

    # 10.4 d: re-sorting while a later page is open. What the product actually does is recorded here
    # rather than assumed: the new order is applied to the whole collection and the open page number is
    # kept, so the rows shown are that same page of the re-sorted collection. The direction is chosen so
    # the page's content really changes, which shows the re-sort reached the open page instead of
    # leaving what was already drawn on screen.
    turn_page("previousPage", 2, 3)
    check(active_page() == "2", f"the second page could not be opened: {active_page()}")
    page_two_before_resort = names()
    check(page_two_before_resort == full_ascending[10:20],
          f"page two is not where it was left: {page_two_before_resort}")
    sort_by(created_header)
    sort_by(created_header)
    check(created_header.get_attribute("aria-sort") == "descending",
          f"the created_at sort was not descending: {created_header.get_attribute('aria-sort')}")
    kept_page = active_page()
    check(kept_page == "2", f"re-sorting moved the user off the open page: {kept_page}")
    page_two_after_resort = names()
    check(page_two_after_resort == created_descending[10:20],
          f"page two of the re-sorted collection is wrong: "
          f"{page_two_after_resort} vs {created_descending[10:20]}")
    check(page_two_after_resort != page_two_before_resort,
          f"the re-sort did not change what the open page shows, so it cannot be shown to reach it: "
          f"{page_two_after_resort}")
    evidence["resort_from_page_two"] = {"open_page_before": "2", "open_page_after": kept_page,
                                        "rows_before_resort": page_two_before_resort,
                                        "rows_after_resort": page_two_after_resort,
                                        "expected_for_kept_page": created_descending[10:20],
                                        "behaviour": "the sort is applied collection-wide and the open "
                                                     "page number is kept"}

    # 10.4 d, the shrinking case: a page that no longer exists has to be corrected rather than left
    # pointing past the end of the list. The row that is removed is the one the last page is actually
    # showing, so the page really loses the row the user is looking at.
    turn_page("nextPage", 3, 3)
    check(active_page() == "3", f"the third page could not be opened: {active_page()}")
    last_page_rows = names()
    check(len(last_page_rows) == 1, f"the third page did not hold a single row: {last_page_rows}")
    victim = next(row for row in stored if row["name"] == last_page_rows[0])
    removed = page.request.delete(server.base + f"{TOKEN_PATH}/{victim['id']}")
    check(removed.status == 204, f"the last page row could not be removed: HTTP {removed.status}")
    remaining = total - 1
    button(card, common["dataTable"]["refresh"]).click()
    expect_total(remaining)
    check(active_page() == "2",
          f"the open page was left beyond the last page after the list shrank: {active_page()}")
    corrected_rows = remaining - 10 * (math.ceil(remaining / 10) - 1)
    check(len(names()) == corrected_rows,
          f"the corrected last page does not hold the rest of the list: {names()}")
    survivors = [row_name for row_name in created_descending if row_name != last_page_rows[0]]
    check(names() == survivors[10:],
          f"the corrected last page is not the tail of the re-sorted collection: "
          f"{names()} vs {survivors[10:]}")
    evidence["shrink_page"] = {"open_page_before": "3", "removed_row": last_page_rows[0],
                               "open_page_after": active_page(), "rows_on_corrected_page": corrected_rows,
                               "behaviour": "the open page is moved back to the last page that exists"}
    for item in platform_tokens(page.request.get(server.base + TOKEN_PATH)):
        answer = page.request.delete(server.base + f"{TOKEN_PATH}/{item['id']}")
        check(answer.status == 204, f"a sorting row could not be removed: HTTP {answer.status}")
    check(platform_tokens(page.request.get(server.base + TOKEN_PATH)) == [],
          "the sorting rows were not all removed")
    evidence["cleanup"] = {"layer": "cleanup", "rows_created": total, "rows_removed": total}
    report["sorting_and_pagination"] = evidence


def test_platform_token_option(page, context, server, artifacts, report, locale, case):
    scope, days = CASES[case]
    k, _ = strings(locale)
    common = json.loads((ROOT / "ui/src/i18n/locales" / locale / "common.json").read_text())
    platform = k["platform"]
    today = current_calendar_date(page.request.get(server.base + TOKEN_PATH))
    name = f"e2e-{report['run_id']}-{case}"
    errors, mutations = [], []
    page.on("pageerror", lambda error: errors.append({"page": str(error)}))
    page.on("console", lambda msg: errors.append({"console": msg.text}) if msg.type == "error" else None)
    page.on("response", lambda r: errors.append({"path": urlsplit(r.url).path, "status": r.status}) if r.status >= 400 else None)
    page.on("request", lambda r: mutations.append({"method": r.method, "path": urlsplit(r.url).path})
        if urlsplit(r.url).path.startswith(TOKEN_PATH) and r.method in {"POST", "DELETE"} else None)
    check(platform_tokens(page.request.get(server.base + TOKEN_PATH)) == [], "fixture tokens not empty")
    exercise_column_preferences(page, common, k, report)
    exercise_sorting_and_pagination(page, server, k, platform, common, report)
    check(platform_tokens(page.request.get(server.base + TOKEN_PATH)) == [], "sorting rows were not cleaned up")
    keys_path = "/api/v1/apikeys"
    initial_keys = collection(page.request.get(server.base + keys_path), extra_fields=("expiry_policy",))
    create = button(page, platform["create"])
    expect(create).to_be_visible()
    dialog = exercise_create_dialog(page, create, k, platform, mutations, report)
    report["token_inventory"] = exercise_token_field_inventory(dialog, k, platform, mutations, today)
    report["name_required"] = exercise_required_name(dialog, k, mutations)
    check(platform_tokens(page.request.get(server.base + TOKEN_PATH)) == [], "rejected name wrote a token")
    report["name_required"]["stored"] = []
    # Only one case pays for the constraint sweep: it depends on server rules, not on the option this
    # case picked, and repeating it twelve times would only lengthen the run.
    if case == "read-0":
        exercise_server_constraints(page, server, report)
    dialog = exercise_minimal_token(page, context, server, artifacts, dialog, k, platform, report)
    submit = button(dialog, k["actions"]["create"])
    expect(dialog.get_by_role("radio")).to_have_count(5)
    expect(dialog.get_by_role("radio", name=platform["scopes"]["read"], exact=True)).to_be_checked()
    dialog.get_by_label(k["table"]["name"], exact=True).fill(name)
    recorded = list(mutations)
    # Choose the opposite first so returning to read and no-expiry is exercised
    # through real interactions, rather than only accepting their defaults.
    for selected_scope in ["all_write" if scope == "read" else "read", scope]:
        radio = dialog.get_by_role("radio", name=platform["scopes"][selected_scope], exact=True)
        radio.check()
        expect(radio).to_be_checked()
    selected_date = today + timedelta(days=days) if days else None
    select_expiry(page, dialog, k["expiry"], selected_date)
    expect(dialog.get_by_role("radio", name=platform["scopes"][scope], exact=True)).to_be_checked()
    check(mutations == recorded, "option selection unexpectedly mutated a token")
    report["evidence"].append({"layer": "ui", "scope": scope,
        "expiry_mode": "date" if selected_date else "none", "calendar_date": str(selected_date) if selected_date else None})
    page.screenshot(path=artifacts.directory / "selected-form.png")
    expected_body = {"name": name, "scope": scope}
    if selected_date:
        expected_body["expires_at"] = wire_deadline(calendar_deadline(selected_date))
    # HTTP Date from the same server brackets creation in server UTC, avoiding
    # dependence on runner clock/latency. Header granularity is one second.
    before = page.request.get(server.base + TOKEN_PATH)
    platform_tokens(before)
    t0 = parsedate_to_datetime(before.headers["date"])
    artifacts.stop_trace(context)
    report["sensitive_phase"] = True
    with page.expect_response(lambda r: urlsplit(r.url).path == TOKEN_PATH and r.request.method == "POST") as created:
        submit.click()
    response = created.value
    check(response.status == 201, f"token create HTTP {response.status}")
    check(response.request.post_data_json == expected_body and not urlsplit(response.url).query, "incorrect scope/expiry POST")
    payload = response.json()
    check(set(payload) == {"token", "item"}, "unexpected creation envelope")
    secret, item = payload["token"], payload["item"]
    artifacts.remember(secret)
    check(isinstance(secret, str) and secret.startswith("gwp_"), "one-time token missing")
    check(set(item) == ITEM_FIELDS and item["name"] == name and item["scope"] == scope, "token item drift/leak")
    check(item["prefix"] == secret[:12] and isinstance(item["id"], int), "incorrect prefix/id")
    created_at = datetime.fromisoformat(item["created_at"].replace("Z", "+00:00"))
    t1 = parsedate_to_datetime(response.headers["date"]) + timedelta(seconds=1)
    check(t0 <= created_at < t1, "creation timestamp outside server time bracket")
    if selected_date:
        expiry = datetime.fromisoformat(item["expires_at"])
        deadline = calendar_deadline(selected_date)
        check(expiry == deadline, "expiry does not match midnight after the selected date")
        rendered_expiry = deadline.strftime("%Y-%m-%d %H:%M")
    else:
        check(item["expires_at"] is None, "zero expiry must persist null")
        rendered_expiry = platform["noExpiry"]
    secret_dialog = page.get_by_role("dialog", name=k["secret"]["title"], exact=True)
    expect(secret_dialog).to_be_visible()
    check(secret_dialog.get_by_text(secret, exact=True).count() == 1, "one-time token display differs")
    button(secret_dialog, k["secret"]["copy"]).click()
    copied = page.evaluate("navigator.clipboard.readText()")
    check(copied == secret, "copy differs from one-time token")
    button(secret_dialog, k["secret"]["saved"]).click()
    expect(secret_dialog).not_to_be_visible()
    page.wait_for_function("secret => !document.documentElement.outerHTML.includes(secret)", arg=secret)
    report["sensitive_phase"] = False
    artifacts.start_trace(context)
    report["evidence"].append({"layer": "request", "method": "POST", "path": TOKEN_PATH,
        "body": expected_body, "status": 201, "server_utc_bracket": [t0.isoformat(), t1.isoformat()], "item": item})
    page.reload()
    row = page.get_by_role("row").filter(has_text=name)
    expect(row).to_have_count(1)
    expect(row).to_contain_text(platform["scopes"][scope])
    expect(row).to_contain_text(rendered_expiry)
    persisted = check_platform_persisted(page.request.get(server.base + TOKEN_PATH), item)
    check(secret not in page.content() and secret not in json.dumps(persisted), "secret leaked on reload/GET")
    report["evidence"].append({"layer": "persistence", "items": persisted, "ui_expiry_local": rendered_expiry})
    code, identity = http(server.base, "GET", "/api/v1/auth/me", copied)
    check(code == 200 and identity["username"] == "admin" and identity["role"] == "admin", "wrong bearer principal")
    code, nodes = http(server.base, "GET", "/api/v1/nodes", copied)
    check(code == 200 and nodes == {"items": [], "total": 0}, "valid token cannot read nodes")
    key_name = name + "-write-proof"
    code, result = http(server.base, "POST", keys_path, copied, {"name": key_name})
    if scope == "read":
        check(code == 403 and result == {"code": "PLATFORM_TOKEN_READ_ONLY", "error": "a read token can only read",
            "params": {"scope": "read"}}, "read scope did not reject mutation precisely")
        check(collection(page.request.get(server.base + keys_path), extra_fields=("expiry_policy",)) == initial_keys, "denied write had side effects")
        permission = {"write_status": code, "body": result, "side_effects": "none"}
    else:
        # Token scopes deliberately exclude credential administration. Prove
        # both this boundary and the separate reversible/irreversible actions.
        check(code == 403 and result["code"] == "PLATFORM_TOKEN_READ_ONLY"
              and result["params"] == {"scope": scope}, "credential creation escaped scope boundary")
        check(collection(page.request.get(server.base + keys_path), extra_fields=("expiry_policy",)) == initial_keys,
              "forbidden credential creation had side effects")
        classes_path = "/api/v1/priority-classes"
        class_name = "e2e-" + uuid.uuid4().hex[:20]
        baseline = priority_classes(page.request.get(server.base + classes_path))
        code, created_class = http(server.base, "POST", classes_path, copied,
                                   {"name": class_name, "value": 5})
        check(code == 201 and created_class["name"] == class_name and created_class["value"] == 5,
              "write scope failed reversible priority-class creation")
        stored = priority_classes(page.request.get(server.base + classes_path))
        check([row for row in stored if row["name"] == class_name] == [created_class],
              "priority class was not independently persisted")
        code, deleted = http(server.base, "DELETE", classes_path + "/" + class_name, copied)
        if scope == "reversible_write":
            check(code == 403 and deleted["code"] == "PLATFORM_TOKEN_READ_ONLY"
                  and deleted["params"] == {"scope": scope}, "reversible scope deleted a resource")
            check(priority_classes(page.request.get(server.base + classes_path)) == stored,
                  "denied deletion changed priority classes")
            cleaned = page.request.delete(server.base + classes_path + "/" + class_name)
            check(cleaned.status == 204, "session cleanup of priority class failed")
        else:
            check(code == 204 and deleted is None, "all-write scope failed irreversible deletion")
        check(priority_classes(page.request.get(server.base + classes_path)) == baseline,
              "priority-class cleanup did not restore baseline")
        permission = {"credential_create_status": 403, "reversible_create_status": 201,
                      "irreversible_delete_status": code, "cleanup": "independent GET equals baseline"}
    code, denied = http(server.base, "GET", TOKEN_PATH, copied)
    check(code == 403 and denied["code"] == "PLATFORM_TOKEN_NOT_ALLOWED" and denied["params"] == {"scope": scope}, "bearer accessed session-only token management")
    used = platform_tokens(page.request.get(server.base + TOKEN_PATH))
    check(len(used) == 1 and used[0]["id"] == item["id"] and used[0]["last_used_at"] is not None, "bearer use not persisted")
    report["evidence"].append({"layer": "runtime", "auth": "copied bearer only; no cookie jar", "nodes_status": 200,
        "permissions": permission, "session_only_status": code, "last_used_at": used[0]["last_used_at"],
        "expiry": "currently valid; exact expiration boundary NOT COVERED"})
    button(row, platform["revoke"]).click()
    confirmation = platform["revokeConfirm"].replace("{{name}}", name)
    popup = page.get_by_role("dialog").filter(has_text=confirmation)
    confirm = button(popup, platform["revoke"])
    expect(confirm).to_be_in_viewport(ratio=1)
    delete_path = f"{TOKEN_PATH}/{item['id']}"
    with page.expect_response(lambda r: urlsplit(r.url).path == delete_path and r.request.method == "DELETE") as deleted:
        confirm.click()
    check(deleted.value.status == 204 and deleted.value.request.post_data is None and not urlsplit(deleted.value.url).query,
        "unexpected revoke response/body/query")
    expect(row).to_have_count(0)
    check(platform_tokens(page.request.get(server.base + TOKEN_PATH)) == [], "revoked token still persisted")
    for method, path, body in [("GET", "/api/v1/nodes", None), ("POST", keys_path, {"name": key_name})]:
        code, denied = http(server.base, method, path, copied, body)
        check(code == 401 and denied["code"] == "AUTHENTICATION_REQUIRED", "revoked token still authorized")
    page.reload()
    expect(page.get_by_text(platform["empty"], exact=True)).to_be_visible()
    expect(row).to_have_count(0)
    # Scope refusals and priority-class probes leave inference credentials
    # unchanged, including after platform token revocation.
    keys_after_token_revoke = collection(page.request.get(server.base + keys_path), extra_fields=("expiry_policy",))
    check(keys_after_token_revoke == initial_keys,
          f"revoked write had side effects: {keys_after_token_revoke}")
    minimal_delete = report["minimal_create"]["delete_path"]
    check(mutations == [{"method": "POST", "path": TOKEN_PATH}, {"method": "DELETE", "path": minimal_delete}]
          + [{"method": "POST", "path": TOKEN_PATH}, {"method": "DELETE", "path": delete_path}],
          "extra token mutations")
    check(not errors, "browser errors: " + str(errors))
    # 12.7's last two halves, after the strict mutation list above so that list keeps describing
    # only the writes this case drives through the UI.
    artifacts.stop_trace(context)
    report["sensitive_phase"] = True
    exercise_revoke_impact(page, server, platform, report["run_id"], report["evidence"], artifacts)
    report["sensitive_phase"] = False
    artifacts.start_trace(context)
    check(page.evaluate("document.documentElement.scrollWidth <= innerWidth"), "horizontal overflow")
    page.screenshot(path=artifacts.directory / "revoked.png")
    report["evidence"].append({"layer": "cleanup", "method": "DELETE", "path": delete_path, "status": 204,
        "get_after_reload": "empty", "revoked_bearer_get_and_post": 401, "inference_keys": "unchanged baseline", "mutations": mutations})


def exercise_revoke_impact(page, server, platform, run_id, evidence, artifacts):
    """12.7 items 3 and 4 for the platform token, whose revoke is a real removal.

    Item 3 (a reference blocks deletion) has no object on this resource. deletePlatformToken
    (internal/server/api/platform_tokens.go:81) maps an invalid id, a not-found row and an
    internal error, and nothing in the in-use family; errors.go defines SERVED_NAME_IN_USE,
    MODEL_IN_USE, IMAGE_IN_USE and STORAGE_IN_USE for four other resources and never
    TOKEN_IN_USE. A token is a credential, not a referenced object, so nothing could be checked
    before removing it - that is the resource's contract, not untested ground.

    Item 4 has two halves and both are measured here. The allowed removal is checked against the
    server's own set rather than a fixed total, because other owned fixtures may still have
    rows: the revoked id must be absent and the set must shrink by exactly one. The failed
    half revokes an id that does not exist, requires 404, and then makes a live token actually
    authenticate - which is stronger than comparing fields, because Store.DeletePlatformToken
    (internal/server/store/platform_tokens.go:129) drops the row and then calls
    platformTokens.forget on the way out, so a failed removal that walked through that branch and
    cached the eviction would break a bystander credential that no field comparison would notice.
    """
    made = None
    witness_id = None
    witness_secret = None
    owned_ids = []
    try:
        def create(name):
            response = page.request.post(server.base + TOKEN_PATH,
                                         data={"name": name, "scope": "read"})
            check(response.status in (200, 201),
                  f"12.7 fixture token HTTP {response.status}")
            body = response.json()
            # The create answers {"token": <plaintext>, "item": {...}}; the plaintext is shown
            # once and is what a real caller authenticates with.
            item = body.get("item") or {}
            ident = item.get("id")
            secret = body.get("token")
            if isinstance(secret, str) and secret:
                artifacts.remember(secret)
            check(type(ident) is int and ident > 0, '12.7 fixture token has no id')
            owned_ids.append(ident)
            check(isinstance(secret, str) and bool(secret),
                  '12.7 fixture token has no plaintext to authenticate with')
            return ident, secret

        made, _ = create(f'e2e-{run_id}-127-target')
        witness_id, witness_secret = create(f'e2e-{run_id}-127-witness')

        before = {row['id'] for row in platform_tokens(page.request.get(server.base + TOKEN_PATH))}
        check(made in before and witness_id in before,
              'the 12.7 fixtures are not both listed before the removal')

        witness_before = next(row for row in platform_tokens(page.request.get(server.base + TOKEN_PATH))
                              if row['id'] == witness_id)

        removed = page.request.delete(server.base + f'{TOKEN_PATH}/{made}')
        check(removed.status == 204, f"removing the target token HTTP {removed.status}")

        after = {row['id'] for row in platform_tokens(page.request.get(server.base + TOKEN_PATH))}
        check(made not in after, 'the removed token is still listed')
        check(len(after) == len(before) - 1,
              f'the token set went {len(before)} -> {len(after)}, expected exactly one fewer')
        check(witness_id in after, 'removing one token took the bystander with it')

        # --- item 4, a failed revoke leaves nothing half-applied
        missing = page.request.delete(server.base + f'{TOKEN_PATH}/999999')
        check(missing.status == 404, f"revoking a missing token HTTP {missing.status}")

        after_failed = {row['id'] for row in platform_tokens(page.request.get(server.base + TOKEN_PATH))}
        check(after_failed == after,
              'a failed revoke changed the token set')

        # The bystander must still authenticate with its own plaintext. This catches an eviction
        # cache that a field comparison cannot see.
        authenticated = http(server.base, "GET", "/api/v1/nodes", witness_secret)
        witness_authenticates = authenticated[0] == 200
        check(witness_authenticates,
              f"a bystander token stopped authenticating after a failed revoke: "
              f"{authenticated[0]} {str(authenticated[1])[:160]}")

        witness_after = next(row for row in platform_tokens(page.request.get(server.base + TOKEN_PATH))
                             if row['id'] == witness_id)
        fields_unchanged = all(witness_after.get(key) == witness_before.get(key)
                               for key in ('name', 'scope', 'expires_at', 'created_at'))

        evidence.append({'layer': 'runtime', 'failed_revoke_leaves_no_partial_change': {
            'missing_revoke_status': 404,
            'witness_id': witness_id,
            'witness_authenticates_after': witness_authenticates,
            'witness_fields_unchanged': fields_unchanged,
            'token_set_before': len(before),
            'token_set_after_removal': len(after),
            'token_set_after_failed_revoke': len(after_failed),
        }})
        evidence.append({'layer': 'request', 'revoke_with_live_credential': {
            'target_id': made,
            'remove_status': 204,
            'absent_after': made not in after,
            'set_shrank_by': len(before) - len(after),
            'bystander_survived': witness_id in after,
            'reference_block_absent': 'no in-use error exists for this resource',
        }})
    finally:
        failures = []
        for ident in owned_ids:
            try:
                cleaned = page.request.delete(server.base + f'{TOKEN_PATH}/{ident}')
                if cleaned.status not in (204, 404):
                    failures.append(f'token {ident} HTTP {cleaned.status}')
            except Exception as exc:
                failures.append(f'token {ident} transport {type(exc).__name__}')
        remaining_owned = None
        try:
            remaining = {row['id'] for row in platform_tokens(page.request.get(server.base + TOKEN_PATH))}
            remaining_owned = sorted(remaining.intersection(owned_ids))
            if remaining_owned:
                failures.append('retained an owned token')
        except Exception as exc:
            failures.append(f'readback {type(exc).__name__}')
        evidence.append({'layer': 'cleanup', 'fixture_token_ids': owned_ids,
                         'remaining_owned': remaining_owned, 'failures': failures})
        check(not failures, '12.7 token cleanup failed: ' + '; '.join(failures))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--case", choices=list(CASES), required=True)
    parser.add_argument("--locale", choices=["en", "zh"], default="en")
    parser.add_argument("--server-bin", type=Path, default=ROOT / "bin/aiseed")
    parser.add_argument("--victoria-bin-dir", type=Path, default=ROOT / "data/victoria-bin")
    parser.add_argument("--artifact-dir", type=Path)
    parser.add_argument("--browser-executable", type=Path, help="Chrome executable; defaults to the installed Chrome channel")
    args = parser.parse_args()
    os.umask(0o077)
    run_id = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ") + "-" + uuid.uuid4().hex[:8]
    artifacts = Artifacts(args.artifact_dir or ROOT / "secrets/e2e" / run_id)
    server = LocalServer(args.server_bin, artifacts.private, victoria_bin_dir=args.victoria_bin_dir)
    manifest_path = ROOT / "test/e2e/coverage/platform-token-options.json"
    manifest = json.loads(manifest_path.read_text())
    check(manifest["test_function"] == test_platform_token_option.__name__, "manifest function differs")
    check([entry["case"] for entry in manifest["cases"]] == list(CASES), "manifest selection differs")
    contract = "aiseed/platform-token/options/" + args.case
    report = {"contract": contract, "case": f"平台 API 令牌 / {args.case} / 期限持久化、权限与吊销生效",
        "run_id": run_id, "status": "NOT_RUN", "locale": args.locale, "timezone": BROWSER_TIMEZONE,
        "source_sha": subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip(),
        "working_tree": "dirty" if subprocess.check_output(["git", "status", "--porcelain"], cwd=ROOT) else "clean",
        "lane": "local-real-server-sqlite", "identity": "admin session creates; copied bearer consumes",
        "viewport": {"width": 1440, "height": 900}, "selection": [contract], "retries": 0, "evidence": [],
        "not_covered": manifest["missing"], "command": ["python3", "test/e2e/platform_token_options.py", *sys.argv[1:]],
        "execution": "N/A: platform authorization has no agent/GPU workload",
        "source_hashes": {str(path.relative_to(ROOT)): digest(path) for path in [Path(__file__).resolve(), manifest_path,
            ROOT / "test/e2e/local_browser_fixture.py", ROOT / "test/e2e/platform_token_read_revoke.py",
            ROOT / "test/e2e/dialog_checks.py",
            ROOT / "ui/src/pages/apikeys/PlatformTokensCard.tsx", ROOT / "internal/server/api/platform_tokens.go",
            ROOT / "internal/server/store/platform_tokens.go"]}}
    try:
        report["binary_sha256"] = digest(args.server_bin)
        report["health"] = server.start()
        report["base_url"] = server.base
        report["owned_server_pid"] = server.process.pid
        with sync_playwright() as play:
            browser = play.chromium.launch(channel=None if args.browser_executable else "chrome",
                                           executable_path=str(args.browser_executable) if args.browser_executable else None,
                                           headless=True)
            context = browser.new_context(viewport=report["viewport"], timezone_id=BROWSER_TIMEZONE, permissions=["clipboard-read", "clipboard-write"],
                locale="zh-CN" if args.locale == "zh" else "en-US")
            page = context.new_page()
            page.set_default_timeout(10000)
            report["browser_version"] = browser.version
            try:
                k, auth = strings(args.locale)
                page.goto(server.base + "/apikeys")
                page.get_by_role("textbox", name=auth["username"], exact=True).fill("admin")
                page.get_by_label(auth["password"], exact=True).fill("aiseed-test-password-2026")
                with page.expect_response(lambda r: urlsplit(r.url).path == "/api/v1/auth/login" and r.request.method == "POST") as login:
                    button(page, auth["submit"]).click()
                check(login.value.status == 200, "browser login failed")
                for cookie in context.cookies():
                    artifacts.remember(cookie["value"])
                expect(page.get_by_role("heading", name=k["title"], exact=True)).to_be_visible()
                report["preflight"] = "PASS"
                artifacts.start_trace(context)
                test_platform_token_option(page, context, server, artifacts, report, args.locale, args.case)
                check(set(manifest["required_evidence"]) <= {e["layer"] for e in report["evidence"]}, "required evidence missing")
                check(all(digest(ROOT / path) == value for path, value in report["source_hashes"].items()), "sources changed during run")
                report["status"] = "VERIFYING_ARTIFACTS"
            except Exception:
                report.update(status="FAIL_TEST", failure=traceback.format_exc(), classification="UNTRIAGED")
                if report.get("preflight") == "PASS" and not report.get("sensitive_phase"):
                    page.screenshot(path=artifacts.directory / "failure.png")
                    (artifacts.directory / "failure-aria.txt").write_text(artifacts.redact(page.locator("body").aria_snapshot()))
                else:
                    report["failure_capture"] = "omitted: credential capture boundary"
            finally:
                artifacts.stop_trace(context)
                context.close()
                browser.close()
    except Exception:
        report.update(status="FAIL_TEST" if report.get("preflight") == "PASS" else "BLOCKED_INFRA", failure=traceback.format_exc())
    finally:
        report["server_stopped"] = server.stop()
        if not report["server_stopped"]:
            report["status"] = "FAIL_TEST"
        log = artifacts.private / "server.log"
        if log.exists():
            (artifacts.directory / "server.log").write_text(artifacts.redact(log.read_text()))
        report["private_state"] = "isolated DB/logs retained; owned server stopped; remove this run directory within 7 days"
        artifacts.write_json("report.json", report)
        try:
            artifacts.scan()
            if report["status"] == "VERIFYING_ARTIFACTS":
                report["status"] = "PASS"
        except Exception:
            report.update(status="FAIL_TEST", artifact_error="credential scan rejected artifact; do not upload")
        artifacts.write_json("report.json", report)
    print(json.dumps({"status": report["status"], "contract": contract, "report": str(artifacts.directory / "report.json")}))
    return 0 if report["status"] == "PASS" else 1


if __name__ == "__main__":
    raise SystemExit(main())
