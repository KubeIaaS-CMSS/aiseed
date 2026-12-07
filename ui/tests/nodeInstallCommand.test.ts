import assert from "node:assert/strict";
import { test } from "node:test";
import { appendInstallOptions } from "../src/nodeInstallCommand.ts";

// The command comes from the server: the drawer only appends local install
// choices. An empty directory is left to the node (/opt/aiseed on Linux,
// ~/aiseed on a Mac), so only a blank field leaves it out; a typed
// /opt/aiseed is kept.
test("an empty install directory is left to the node, a typed one is passed", () => {
  assert.equal(appendInstallOptions("base", "  "), "base");
  assert.equal(appendInstallOptions("base", ""), "base");
  assert.equal(appendInstallOptions("base", "/opt/aiseed"), "base --install-dir /opt/aiseed");
});

test("install directory is one shell word even with spaces", () => {
  assert.equal(appendInstallOptions("base", " /srv/gpu works "), "base --install-dir '/srv/gpu works'");
});

test("--no-systemd is appended after the install directory", () => {
  assert.equal(appendInstallOptions("base"), "base");
  assert.equal(appendInstallOptions("base", "/srv/aiseed", true), "base --install-dir /srv/aiseed --no-systemd");
  assert.equal(appendInstallOptions("base", undefined, true), "base --no-systemd");
});
