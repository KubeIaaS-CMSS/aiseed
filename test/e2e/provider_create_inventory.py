"""First-open inventory of the RunPod account dialog."""
from __future__ import annotations

import re

from platform_token_read_revoke import check
from playwright.sync_api import expect


def exercise_provider_create_inventory(dialog, copy, label, endpoint_default, endpoint_placeholder, key_placeholder):
    """Labels, types, required flags, defaults, and the API key visibility control."""
    key = dialog.get_by_role("textbox", name=label("api_key"), exact=True)
    password_toggle = dialog.get_by_role("button", name=re.compile(r"password|密码", re.I))
    expect(password_toggle).to_have_count(1)
    expect(password_toggle).to_be_visible()
    expect(key).to_have_attribute("type", "password")
    expect(key).to_be_empty()
    expect(key).to_have_attribute("placeholder", key_placeholder)
    expect(key).to_have_attribute("aria-required", "true")
    check(key.get_attribute("maxlength") is None, "the API key has a maximum length")
    name = dialog.get_by_role("textbox", name=copy["config"]["name"], exact=True)
    expect(name).to_be_visible()
    expect(name).to_be_empty()
    expect(name).to_have_attribute("aria-required", "true")
    check(name.get_attribute("type") in (None, "text"), "the name is not a text input")
    check(name.get_attribute("maxlength") is None, "the name has a maximum length")
    expect(name).to_have_attribute(
        "placeholder", copy["config"]["namePlaceholder"].replace("{{kind}}", copy["kind"]["runpod"]))
    endpoint = dialog.get_by_role("textbox", name=label("endpoint"), exact=True)
    expect(endpoint).to_be_visible()
    expect(endpoint).to_have_value(endpoint_default)
    expect(endpoint).to_have_attribute("placeholder", endpoint_placeholder)
    check(endpoint.get_attribute("type") in (None, "text"), "the endpoint is not a text input")
    check(endpoint.get_attribute("aria-required") != "true", "the endpoint is required")
    check(endpoint.get_attribute("maxlength") is None, "the endpoint has a maximum length")
    kind = dialog.get_by_role("combobox", name=copy["config"]["type"], exact=True)
    expect(kind).to_contain_text(copy["kind"]["runpod"])
    expect(kind).to_have_count(1)
    expect(dialog.get_by_role("spinbutton")).to_have_count(0)
    expect(dialog.get_by_role("textbox")).to_have_count(3)
    return {
        "kind": copy["kind"]["runpod"],
        "name_empty": True,
        "name_required": True,
        "endpoint_default": endpoint_default,
        "endpoint_placeholder": endpoint_placeholder,
        "endpoint_required": False,
        "api_key_empty": True,
        "api_key_type": "password",
        "api_key_placeholder": key_placeholder,
        "api_key_required": True,
        "visibility_controls": 1,
        "spinbuttons": 0,
        "textboxes": 3,
    }
