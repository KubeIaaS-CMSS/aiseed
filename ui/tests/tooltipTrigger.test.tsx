import "./helpers/dom.ts";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
const { cleanup, render, screen } = await import("@testing-library/react");
const { Button } = await import("../src/components/ui/button.tsx");
const { Tooltip } = await import("../src/components/ui/tooltip.tsx");
afterEach(cleanup);

// A tooltip trigger owns hover/focus behaviour, not the child's action: Base UI
// injects its own onClick to open the bubble, and spreading it over the child's
// handler would silently drop the button's onClick. Every icon button in a
// tooltip depends on the two being composed rather than replaced.
test("a tooltip trigger keeps the child's onClick", async () => {
  let clicks = 0;
  render(<Tooltip content="Renew"><Button onClick={() => { clicks += 1; }} aria-label="Renew">Renew</Button></Tooltip>);
  screen.getByRole("button", { name: "Renew" }).click();
  assert.equal(clicks, 1);
});
