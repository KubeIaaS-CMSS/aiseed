import { createI18n, dom } from "./helpers/dom.ts";
import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React, { useState } from "react";
import { I18nextProvider } from "react-i18next";
import type { Instance } from "../src/api.ts";
import { buildPayload, draftToFormValues } from "../src/pages/deploy/deployHelpers.ts";
const { cleanup, render, screen, waitFor } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { default: Control } = await import("../src/pages/deploy/ContainerResourceLimitControl.tsx");
const { default: Resources } = await import("../src/pages/InstanceContainerResources.tsx");
afterEach(cleanup);
after(() => dom.window.close());

test("the resource control keeps inherit, unlimited and a stated CPU limit distinct", async () => {
 const { i18n } = await createI18n(["deploy","common"], "en");
 const values: (number|undefined)[] = [];
 function Harness() { const [value, setValue] = useState<number|undefined>(0); return <Control label="CPU" scale={1000} value={value} onChange={(v) => { values.push(v); setValue(v); }} />; }
 render(<I18nextProvider i18n={i18n}><Harness /></I18nextProvider>);
 const user = userEvent.setup();
 const select = screen.getByRole("combobox");
 async function choose(name:string, steps:number) {
  select.focus();
  await user.keyboard("{ArrowDown}");
  await screen.findByRole("option",{name:"Inherit"});
  await user.keyboard("{Home}");
  await waitFor(()=>assert.equal(document.activeElement,screen.getByRole("option",{name:"Inherit"})));
  for(let i=0;i<steps;i++) await user.keyboard("{ArrowDown}");
  await waitFor(()=>assert.equal(document.activeElement,screen.getByRole("option",{name})));
  await user.keyboard("{Enter}");
  await waitFor(()=>assert.equal(select.getAttribute("aria-expanded"),"false"));
 }
 await choose("Unlimited",1);
 assert.equal(values.at(-1),-1);
 await choose("Specify",2);
 await user.type(screen.getByRole("spinbutton", {name:"CPU"}),"2.5");
 assert.equal(values.at(-1),2500);
 await choose("Inherit",0);
 assert.equal(values.at(-1),0);
});

test("a draft round-trips independent resource sentinel values", () => {
 const request = { model_id:1, engine:"vllm", name:"limits", served_name:"limits", container_resources:{cpu_millis:-1,memory_bytes:32*2**30} };
 const values = draftToFormValues(request);
 assert.equal(values.container_cpu_millis,-1);
 assert.equal(values.container_memory_bytes,32*2**30);
 const payload = buildPayload(values);
 assert.deepEqual(payload.payload.container_resources, request.container_resources);
});

test("instance limits show the captured values and the server's next generation in both languages", async () => {
 for (const language of ["en","zh"] as const) {
  const { i18n } = await createI18n(["deploy"],language);
  render(<I18nextProvider i18n={i18n}><Resources inst={{resources:{cpu_millis:2500,memory_bytes:8*2**30,cpu_source:"deployment",memory_source:"template"},next_unlimited:true} as Instance} /></I18nextProvider>);
  assert.match(screen.getByText(/8 GiB/).textContent || "", /2.5/);
  assert.ok(screen.getByText(language === "en" ? "Limits on next start" : "下次启动上限"));
  assert.ok(screen.getByText(language === "en" ? "Unlimited" : "不限"));
  cleanup();
 }
});

test("legacy recorded limits are labelled as configuration", async () => {
 const { i18n } = await createI18n(["deploy"],"en");
 render(<I18nextProvider i18n={i18n}><Resources inst={{resources:{cpu_millis:0,memory_bytes:8*2**30,cpu_source:"none",memory_source:"legacy_docker_args"}} as Instance} /></I18nextProvider>);
 assert.ok(screen.getByText("Legacy configured limits"));
 assert.equal(screen.queryByText("Current container limits"),null);
});
