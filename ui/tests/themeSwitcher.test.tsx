import React from "react";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import { createI18n, dom } from "./helpers/dom.ts";
import { I18nextProvider } from "react-i18next";

const { cleanup, render, screen } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { default: ThemeSwitcher } = await import("../src/components/ThemeSwitcher.tsx");

// The component writes the bare global `localStorage`; expose jsdom's store so
// both the component and the assertions use the same object.
Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });
// jsdom's location.reload prints "Not implemented: navigation" but never throws;
// expose it so the component's bare `location` resolves in this Node context.
Object.defineProperty(globalThis, "location", { value: dom.window.location, configurable: true });

afterEach(() => {
  cleanup();
  localStorage.clear();
  delete dom.window.document.documentElement.dataset.theme;
});

for (const current of ["light", "dark"] as const) {
  test(`theme switcher writes both preview keys while ${current}`, async () => {
    dom.window.document.documentElement.dataset.theme = current;
    const { i18n, locale } = await createI18n(["theme"], "zh");
    const user = userEvent.setup();
    render(<I18nextProvider i18n={i18n}><ThemeSwitcher /></I18nextProvider>);

    const next = current === "dark" ? "light" : "dark";
    const label = locale.theme[current === "dark" ? "toLight" : "toDark"];
    await user.click(screen.getByRole("button", { name: label }));

    assert.equal(localStorage.getItem("aiseed.themePreview"), "1");
    assert.equal(localStorage.getItem("aiseed.theme"), next);
  });
}
