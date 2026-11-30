import React from "react";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import { dom } from "./helpers/dom.ts";

const { cleanup, render } = await import("@testing-library/react");
const branding = await import("../src/branding.tsx");
const { BrandMark, DEFAULT_LOGO, DEFAULT_LOGO_DARK } = branding;

afterEach(() => {
  cleanup();
  delete dom.window.document.documentElement.dataset.theme;
});

function renderedSrc(logo: string): string | null {
  const { container } = render(<BrandMark logo={logo} label="AISeed" />);
  return container.querySelector("img.app-brand-logo")?.getAttribute("src") ?? null;
}

test("built-in logo follows the active theme", () => {
  delete dom.window.document.documentElement.dataset.theme;
  assert.equal(renderedSrc(""), DEFAULT_LOGO, "no theme attribute falls back to the light wordmark");

  cleanup();
  dom.window.document.documentElement.dataset.theme = "light";
  assert.equal(renderedSrc(""), DEFAULT_LOGO, "light theme uses the light wordmark");

  cleanup();
  dom.window.document.documentElement.dataset.theme = "dark";
  assert.equal(renderedSrc(""), DEFAULT_LOGO_DARK, "dark theme uses the brightness-lifted wordmark");
});

test("a custom logo stays untouched in either theme", () => {
  const custom = "data:image/png;base64,AAAA";
  dom.window.document.documentElement.dataset.theme = "dark";
  assert.equal(renderedSrc(custom), custom, "dark theme leaves the administrator's logo alone");
});
