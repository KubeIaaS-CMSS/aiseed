import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";

const { i18n } = await createI18n(["nodes"], "zh");
const { cleanup, fireEvent, render, screen, waitFor } = await import("@testing-library/react");
const { NodeDuplicateIdentityTag } = await import("../src/components/NodeDuplicateIdentityTag.tsx");
type NodeT = import("../src/api.ts").Node;

afterEach(() => cleanup());

const node = {
  uuid: "ca6a57825e52d65feb44dc27880446cc",
  state: "online",
  hostname: "ai-ebm-6",
  os: "linux", kernel: "4.19.90", arch: "arm64", cpu_model: "",
  cpu_cores: 192, mem_total_gib: 2014, disk_total_gib: 38, gpu_count: 8,
  gpus: [],
} as unknown as NodeT;

const show = (n: NodeT) => render(<I18nextProvider i18n={i18n}>{<NodeDuplicateIdentityTag node={n} />}</I18nextProvider>);

// Two hosts on one node credential replace each other's session, so the node
// keeps changing its name and hostname. The tag names the other host, because
// stopping that agent, or enrolling it as a node of its own, is the fix.
test("another host presenting this node's identity is named", async () => {
  show({ ...node, duplicate_host: "ai-ebm-2", duplicate_seen_at: "2026-12-07T11:47:00Z" });
  const tag = screen.getByText("身份冲突");
  const label = tag.closest("[aria-label]");
  assert.ok(label, "the detail is available to assistive technology");
  assert.match(label.getAttribute("aria-label") ?? "", /ai-ebm-2/);
  fireEvent.focus(label);
  const tip = await waitFor(() => screen.getByRole("tooltip"));
  // It says what to do, not only what happened.
  assert.match(tip.textContent ?? "", /ai-ebm-2/);
  assert.match(tip.textContent ?? "", /停掉多余的那台 agent/);
});

test("a node only one host presents says nothing", () => {
  const { container } = show(node);
  assert.equal(container.textContent, "");
});
