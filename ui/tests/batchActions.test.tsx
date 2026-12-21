import assert from "node:assert/strict";
import fs from "node:fs";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { JSDOM } from "jsdom";
import React from "react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";

const closeChannels = trackMessageChannels();
const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
for (const name of ["window", "document", "navigator", "HTMLElement", "HTMLInputElement", "SVGElement", "Element", "Node", "MutationObserver", "ShadowRoot", "KeyboardEvent", "Document", "HTMLBodyElement"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });
Object.defineProperty(globalThis, "getComputedStyle", { value: (element: Element) => dom.window.getComputedStyle(element), configurable: true });
Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }) });
Object.defineProperty(globalThis, "requestAnimationFrame", { value: (callback: () => void) => setTimeout(callback, 0), configurable: true });
Object.defineProperty(globalThis, "cancelAnimationFrame", { value: (id: ReturnType<typeof setTimeout>) => clearTimeout(id), configurable: true });
class ResizeObserverStub { observe() {} unobserve() {} disconnect() {} }
Object.defineProperty(globalThis, "ResizeObserver", { value: ResizeObserverStub, configurable: true });
class Events { addEventListener() {} removeEventListener() {} close() {} }
Object.defineProperty(globalThis, "EventSource", { value: Events, configurable: true });

const read = (ns: string) => JSON.parse(fs.readFileSync(new URL(`../src/i18n/locales/en/${ns}.json`, import.meta.url), "utf8"));
const models = read("models");
const i18n = createInstance();
await i18n.use(initReactI18next).init({ lng: "en", fallbackLng: "en", resources: { en: { models, common: read("common"), resourceBatch: read("resourceBatch") } }, defaultNS: "models", interpolation: { escapeValue: false } });

const { cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { default: BatchActions, useBatchSelection } = await import("../src/components/resourceTable/BatchActions.tsx");
const originalFetch=globalThis.fetch;
afterEach(()=>{cleanup();globalThis.fetch=originalFetch;});
after(()=>{closeChannels();dom.window.close();});
const caps={max_items:100,actions:["delete"]};
function Fixture({filter={q:"current"}}:{filter?:{q:string}}) {
 const selection=useBatchSelection(filter);
 return <I18nextProvider i18n={i18n}>
  <button onClick={()=>selection.setIDs([2,1])}>Pick two</button>
  <BatchActions resource="models" capabilities={caps} filter={filter} selection={selection} onChanged={()=>{}} />
 </I18nextProvider>;
}

test("batch confirmation shows the server scope then sends one exact ID request and each result",async()=>{
 const calls:Array<{url:string,body:unknown}>=[];
 globalThis.fetch=async(input,init)=>{
  calls.push({url:String(input),body:JSON.parse(String(init?.body))});
  return new Response(JSON.stringify(String(input).endsWith("/preview")
   ?{...caps,items:[{id:2,name:"server-two",status:"eligible"},{id:1,name:"server-one",status:"ineligible",error:{code:"MODEL_IN_USE",message:"referenced"}}]}
   :{items:[{id:2,status:"succeeded"},{id:1,status:"failed",error:{code:"MODEL_IN_USE",message:"referenced"}}]}),{status:200});
 };
 render(<Fixture/>);
 fireEvent.click(screen.getByRole("button",{name:"Pick two"}));
 fireEvent.click(screen.getByRole("button",{name:"Delete registration"}));
 const dialog=await screen.findByRole("dialog");
 await within(dialog).findByText("server-two");
 assert.equal(calls.length,1);
 const confirm=within(dialog).getByRole("button",{name:"Confirm batch"});
 confirm.focus();await userEvent.setup().keyboard("{Enter}");
 await within(dialog).findByText("Succeeded");
 assert.equal(calls.length,2);
 assert.deepEqual(calls[1],{url:"/api/v1/models/batch/delete",body:{ids:[2,1]}});
 assert.ok(within(dialog).getByText("Failed"));
 assert.ok(within(dialog).getByText("server-one"));
});

test("current-filter selection is resolved by server and cleared when filters change",async()=>{
 const calls:unknown[]=[];
 globalThis.fetch=async(_input,init)=>{calls.push(JSON.parse(String(init?.body)));return new Response(JSON.stringify({...caps,items:[{id:3,name:"matched-three",status:"eligible"}]}),{status:200});};
 const view=render(<Fixture/>);
 fireEvent.click(screen.getByRole("button",{name:"Select current filter"}));
 fireEvent.click(screen.getByRole("button",{name:"Delete registration"}));
 await screen.findByText("matched-three");
 assert.deepEqual(calls,[{filter:{q:"current"}}]);
 view.rerender(<Fixture filter={{q:"new"}}/>);
 await waitFor(()=>assert.equal(screen.queryByRole("dialog"),null));
 assert.equal((screen.getByRole("button",{name:"Delete registration"}) as HTMLButtonElement).disabled,true);
});

test("batch preview loading and failure prevent writes and allow retry",async()=>{
 let reject:(error:Error)=>void=()=>{};
 globalThis.fetch=()=>new Promise((_resolve,no)=>{reject=no;});
 render(<Fixture/>);
 fireEvent.click(screen.getByRole("button",{name:"Pick two"}));
 fireEvent.click(screen.getByRole("button",{name:"Delete registration"}));
 const dialog=await screen.findByRole("dialog");
 assert.equal((within(dialog).getByRole("button",{name:"Confirm batch"}) as HTMLButtonElement).disabled,true);
 reject(new Error("preview unavailable"));
 await within(dialog).findByText("preview unavailable");
 assert.ok(within(dialog).getByRole("button",{name:"Retry"}));
 assert.equal((within(dialog).getByRole("button",{name:"Confirm batch"}) as HTMLButtonElement).disabled,true);
});

for (const mode of ["explicit", "filter"] as const) {
 test(`changing predicates away and back never restores ${mode} selection`, async () => {
  const view = render(<Fixture />);
  fireEvent.click(screen.getByRole("button", {name: mode === "explicit" ? "Pick two" : "Select current filter"}));
  assert.equal((screen.getByRole("button", {name:"Delete registration"}) as HTMLButtonElement).disabled, false);
  view.rerender(<Fixture filter={{q:"other"}} />);
  assert.equal((screen.getByRole("button", {name:"Delete registration"}) as HTMLButtonElement).disabled, true);
  view.rerender(<Fixture filter={{q:"current"}} />);
  assert.equal((screen.getByRole("button", {name:"Delete registration"}) as HTMLButtonElement).disabled, true);
 });
}
