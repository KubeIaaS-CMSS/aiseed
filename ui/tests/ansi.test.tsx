import assert from "node:assert/strict";
import { test } from "node:test";

const { parseAnsi, parseAnsiToNodes, hasAnsi } = await import("../src/utils/ansi.tsx");

test("plain line comes back as one unstyled segment", () => {
  const segs = parseAnsi("server started on port 8000");
  assert.equal(segs.length, 1);
  assert.equal(segs[0].text, "server started on port 8000");
  assert.deepEqual(segs[0].styles, {});
});

test("hasAnsi detects escapes and passes plain text", () => {
  assert.equal(hasAnsi("\u001b[32mINFO\u001b[0m rest"), true);
  assert.equal(hasAnsi("no escapes here"), false);
});

test("green foreground colors the segment and reset returns to default", () => {
  const segs = parseAnsi("\u001b[32mINFO\u001b[0m plain");
  assert.equal(segs.length, 2);
  assert.equal(segs[0].text, "INFO");
  assert.equal(segs[0].styles.color, "#00AA00");
  assert.equal(segs[1].text, " plain");
  assert.equal(segs[1].styles.color, undefined);
});

test("bold and 256-color codes apply", () => {
  // 38;5;196 is xterm-256 red.
  const segs = parseAnsi("\u001b[1;38;5;196mERR\u001b[0m");
  assert.equal(segs[0].text, "ERR");
  assert.equal(segs[0].styles.fontWeight, "bold");
  // xterm-256 color 196 lands in the 6x6x6 cube as pure red.
  assert.equal(segs[0].styles.color, "rgb(255,0,0)");
});

test("multiple style runs preserve order", () => {
  const segs = parseAnsi("a\u001b[31mred\u001b[32mgreen\u001b[0mend");
  assert.deepEqual(
    segs.map((s) => s.text),
    ["a", "red", "green", "end"],
  );
  assert.equal(segs[1].styles.color, "#AA0000");
  assert.equal(segs[2].styles.color, "#00AA00");
});

test("true color 38;2;R;G;B applies", () => {
  const segs = parseAnsi("\u001b[38;2;255;0;255mmagenta\u001b[0m");
  assert.equal(segs[0].text, "magenta");
  assert.equal(segs[0].styles.color, "rgb(255,0,255)");
});

test("vLLM-shaped line renders nodes without throwing", () => {
  const nodes = parseAnsiToNodes("\u001b[36mINFO\u001b[0m engine.py:148] Initializing an LLM engine");
  assert.equal(nodes.length, 2);
});
