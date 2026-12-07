import assert from "node:assert/strict";
import fs from "node:fs";
import { afterEach, test } from "node:test";
import { JSDOM } from "jsdom";
import React from "react";
import { MemoryRouter } from "react-router-dom";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";

const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
for (const name of ["window", "document", "navigator", "HTMLElement", "SVGElement", "Element", "Node", "MutationObserver", "ShadowRoot"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(globalThis, "getComputedStyle", { value: (element: Element) => dom.window.getComputedStyle(element), configurable: true });
Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }) });
class ResizeObserverStub { observe() {} unobserve() {} disconnect() {} }
Object.defineProperty(globalThis, "ResizeObserver", { value: ResizeObserverStub, configurable: true });

const load = (lng: string) => JSON.parse(fs.readFileSync(new URL(`../src/i18n/locales/${lng}/networks.json`, import.meta.url), "utf8"));
const en = load("en");
const i18n = createInstance();
await i18n.use(initReactI18next).init({
  lng: "en",
  fallbackLng: "en",
  resources: { en: { networks: en } },
  defaultNS: "networks",
  interpolation: { escapeValue: false },
});

const { act, cleanup, fireEvent, render, screen, within } = await import("@testing-library/react");
const userEventModule = await import("@testing-library/user-event");
const userEvent = userEventModule.default;
const NetworkTopologyGuide = (await import("../src/pages/networks/topology/NetworkTopologyGuide.tsx")).default;

afterEach(() => cleanup());

const tp = en.topology;
const renderGuide = () => render(<I18nextProvider i18n={i18n}><MemoryRouter initialEntries={["/networks/guide"]}><NetworkTopologyGuide /></MemoryRouter></I18nextProvider>);
const bodyRows = () => screen.getAllByRole("row").filter((row) => row.closest("tbody"));

test("the simple topology lists the three settings it draws", () => {
  renderGuide();
  assert.ok(screen.getByRole("group", { name: tp.diagram.simpleLabel }));
  assert.ok(screen.getByText(tp.simple.heading));
  const rows = bodyRows();
  assert.equal(rows.length, 3);
  assert.ok(within(rows[0]).getByText(tp.simple.rows["1"].name));
  assert.ok(within(rows[0]).getByText(tp.kind.listen));
  assert.ok(within(rows[0]).getByText(tp.simple.rows["1"].not), "the listen address says it does not decide the address others use");
  const legend = screen.getByLabelText(tp.legend.title);
  for (const key of ["external", "management", "serving", "storageSync", "compute", "hostAccess"]) {
    assert.ok(within(legend).getByText(tp.legend[key]));
  }
});

test("switching to the complex topology shows all eight settings", async () => {
  const user = userEvent.setup();
  renderGuide();
  await user.click(screen.getByText(tp.complex.tab));
  assert.ok(screen.getByRole("group", { name: tp.diagram.complexLabel }));
  const rows = bodyRows();
  assert.equal(rows.length, 8);
  assert.ok(within(rows[2]).getByText(tp.complex.rows["3"].name));
  assert.match(tp.complex.rows["3"].not, /--server/);
  assert.ok(within(rows[2]).getByText(tp.complex.rows["3"].not));
  assert.ok(within(rows[7]).getByText(tp.kind.optional));
});

test("pointing at a marker highlights its row and fades the other lines", async () => {
  const user = userEvent.setup();
  renderGuide();
  await user.click(screen.getByText(tp.complex.tab));
  const marker = screen.getByRole("button", { name: "Setting 5" });
  fireEvent.mouseEnter(marker);
  assert.equal(marker.getAttribute("aria-pressed"), "true");
  const rows = bodyRows();
  assert.ok(rows[4].className.includes("net-topo-lit"));
  assert.ok(!rows[0].className.includes("net-topo-lit"));
  const svg = screen.getByRole("group", { name: tp.diagram.complexLabel });
  const serving = [...svg.querySelectorAll('[data-ref="f5"]')];
  const others = [...svg.querySelectorAll("[data-ref]")].filter((el) => el.getAttribute("data-ref") !== "f5");
  assert.ok(serving.length > 0 && serving.every((el) => !el.classList.contains("dimmed")));
  assert.ok(others.length > 0 && others.every((el) => el.classList.contains("dimmed")));
  const markers = screen.getAllByRole("button", { name: /^Setting \d$/ });
  assert.equal(markers.length, 8);
  for (const m of markers) {
    assert.equal(m.classList.contains("dimmed"), m !== marker, `${m.getAttribute("aria-label")} fades unless it is the one pointed at`);
  }
  fireEvent.mouseLeave(marker);
  assert.equal(svg.querySelectorAll(".dimmed").length, 0);
});

test("rows and markers are reachable from the keyboard", async () => {
  const user = userEvent.setup();
  renderGuide();
  const svg = screen.getByRole("group", { name: tp.diagram.simpleLabel });
  const marker1 = screen.getByRole("button", { name: "Setting 1" });
  assert.equal(marker1.getAttribute("tabindex"), "0");
  act(() => marker1.focus());
  assert.ok(bodyRows()[0].className.includes("net-topo-lit"));
  act(() => marker1.blur());
  assert.ok(bodyRows().every((row) => row.getAttribute("tabindex") === "0"));
  act(() => bodyRows()[2].focus());
  assert.ok(bodyRows()[2].className.includes("net-topo-lit"));
  assert.equal(screen.getByRole("button", { name: "Setting 3" }).getAttribute("aria-pressed"), "true");
  assert.ok([...svg.querySelectorAll('[data-ref="s1"]')].every((el) => el.classList.contains("dimmed")));
  act(() => bodyRows()[2].blur());
  assert.equal(svg.querySelectorAll(".dimmed").length, 0);
  // Switching layouts clears the highlight.
  await user.click(screen.getByText(tp.complex.tab));
  assert.equal(screen.getByRole("group", { name: tp.diagram.complexLabel }).querySelectorAll(".dimmed").length, 0);
});

test("demo starts off and walks the simple topology one setting at a time", async () => {
  const user = userEvent.setup();
  renderGuide();
  const svg = screen.getByRole("group", { name: tp.diagram.simpleLabel });
  assert.equal(svg.querySelectorAll(".flow-dot").length, 0, "no packets while idle");
  assert.equal(svg.querySelectorAll(".dimmed").length, 0);

  await user.click(screen.getByRole("button", { name: tp.demo.start }));
  assert.equal(svg.querySelectorAll(".flow-dot").length, 2, "step 1 animates the two inbound links");
  assert.ok([...svg.querySelectorAll('[data-ref="s1"]')].every((el) => !el.classList.contains("dimmed")));
  assert.ok([...svg.querySelectorAll('[data-ref="s2"]')].every((el) => el.classList.contains("dimmed")));
  assert.ok(bodyRows()[0].className.includes("net-topo-lit"));
  const noteText = () => document.querySelector(".net-topo-demo-note")?.textContent ?? "";
  assert.ok(noteText().includes(tp.simple.rows["1"].name));
  assert.ok(noteText().includes(tp.simple.rows["1"].where));
  assert.ok(noteText().includes(tp.simple.rows["1"].does));
  assert.ok(noteText().includes(tp.demo.whereLabel));
  assert.ok(noteText().includes(tp.demo.doesLabel));

  await user.click(screen.getByRole("button", { name: tp.demo.next }));
  assert.equal(svg.querySelectorAll(".flow-dot").length, 3, "step 2 animates management and storage links");
  assert.ok(bodyRows()[1].className.includes("net-topo-lit"));
  assert.ok(noteText().includes(tp.simple.rows["2"].name));

  await user.click(screen.getByRole("button", { name: tp.demo.next }));
  assert.equal(svg.querySelectorAll(".flow-dot").length, 2, "step 3 animates the compute link both ways");
  assert.ok(bodyRows()[2].className.includes("net-topo-lit"));
  assert.ok(noteText().includes(tp.simple.rows["3"].name));
});

test("demo pauses, resumes and exits without touching hover", async () => {
  const user = userEvent.setup();
  renderGuide();
  const svg = screen.getByRole("group", { name: tp.diagram.simpleLabel });
  await user.click(screen.getByRole("button", { name: tp.demo.start }));
  assert.ok(screen.getByRole("button", { name: tp.demo.pause }));
  await user.click(screen.getByRole("button", { name: tp.demo.pause }));
  assert.ok(screen.getByRole("button", { name: tp.demo.play }));
  await user.click(screen.getByRole("button", { name: tp.demo.prev }));
  assert.ok(bodyRows()[2].className.includes("net-topo-lit"), "previous wraps from step 1 to step 3");
  await user.click(screen.getByRole("button", { name: tp.demo.exit }));
  assert.equal(svg.querySelectorAll(".flow-dot").length, 0);
  assert.equal(svg.querySelectorAll(".dimmed").length, 0);
  assert.ok(bodyRows().every((row) => !row.className.includes("net-topo-lit")));

  const marker = screen.getByRole("button", { name: "Setting 2" });
  fireEvent.mouseEnter(marker);
  assert.ok(bodyRows()[1].className.includes("net-topo-lit"), "hover still works after leaving demo");
});

test("switching topology resets the demo to its first step", async () => {
  const user = userEvent.setup();
  renderGuide();
  await user.click(screen.getByRole("button", { name: tp.demo.start }));
  await user.click(screen.getByRole("button", { name: tp.demo.next }));
  assert.ok(bodyRows()[1].className.includes("net-topo-lit"));
  await user.click(screen.getByText(tp.complex.tab));
  const svg = screen.getByRole("group", { name: tp.diagram.complexLabel });
  assert.equal(bodyRows().length, 8);
  assert.ok(screen.getByRole("button", { name: tp.demo.exit }), "demo controls work on both topologies");
  assert.equal(svg.querySelectorAll(".flow-dot").length, 2, "complex step 1 animates the two inbound links");
  assert.ok(bodyRows()[0].className.includes("net-topo-lit"));
  assert.ok(bodyRows()[1].className.includes("net-topo-lit"), "the ①② group highlights both rows");
  assert.ok(bodyRows()[2].className.includes("net-topo-lit") === false);
  const note = document.querySelector(".net-topo-demo-note")?.textContent ?? "";
  assert.ok(note.includes(tp.demo.groups.complex["1"].label));
  assert.ok(note.includes(tp.demo.whereLabel));
  assert.ok(note.includes(tp.demo.doesLabel));
});

test("the complex topology walks six traffic stories, including two-row groups", async () => {
  const user = userEvent.setup();
  renderGuide();
  await user.click(screen.getByText(tp.complex.tab));
  await user.click(screen.getByRole("button", { name: tp.demo.start }));
  const svg = screen.getByRole("group", { name: tp.diagram.complexLabel });
  const note = () => document.querySelector(".net-topo-demo-note")?.textContent ?? "";
  const rowsLit = () => bodyRows().map((row, i) => row.className.includes("net-topo-lit") ? i : -1).filter(i => i >= 0);

  assert.deepEqual(rowsLit(), [0, 1], "①② listen separately");
  assert.equal(svg.querySelectorAll(".flow-dot").length, 2);
  await user.click(screen.getByRole("button", { name: tp.demo.next }));
  assert.deepEqual(rowsLit(), [2, 3], "③④ agent and management network");
  assert.equal(svg.querySelectorAll(".flow-dot").length, 2);
  await user.click(screen.getByRole("button", { name: tp.demo.next }));
  assert.deepEqual(rowsLit(), [4], "⑤ serving network");
  assert.equal(svg.querySelectorAll(".flow-dot").length, 2);
  await user.click(screen.getByRole("button", { name: tp.demo.next }));
  assert.deepEqual(rowsLit(), [5], "⑥ storage sync");
  assert.equal(svg.querySelectorAll(".flow-dot").length, 2);
  await user.click(screen.getByRole("button", { name: tp.demo.next }));
  assert.deepEqual(rowsLit(), [6], "⑦ compute network");
  assert.equal(svg.querySelectorAll(".flow-dot").length, 2);
  await user.click(screen.getByRole("button", { name: tp.demo.next }));
  assert.deepEqual(rowsLit(), [7], "⑧ optional host access");
  assert.equal(svg.querySelectorAll(".flow-dot").length, 1);
  assert.ok(note().includes(tp.demo.groups.complex["6"].label));
  await user.click(screen.getByRole("button", { name: tp.demo.next }));
  assert.deepEqual(rowsLit(), [0, 1], "wraps back to the first group");
  assert.equal(screen.getByLabelText(tp.demo.title).querySelectorAll(".net-topo-demo-dots i").length, 6);
});

test("both locales translate every topology string", () => {
  const zh = load("zh").topology;
  const keys = (obj: Record<string, unknown>, prefix = ""): string[] =>
    Object.entries(obj).flatMap(([k, v]) => (typeof v === "object" && v ? keys(v as Record<string, unknown>, `${prefix}${k}.`) : [`${prefix}${k}`]));
  assert.deepEqual(keys(zh).sort(), keys(tp).sort());
});
