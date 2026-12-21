import assert from "node:assert/strict";
import fs from "node:fs";
import { after, afterEach, beforeEach, test } from "node:test";
import { JSDOM } from "jsdom";
import React from "react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
const dom = new JSDOM("<!doctype html><html><body></body></html>", {url:"http://localhost",pretendToBeVisual:true});
for (const name of ["window","document","navigator","HTMLElement","HTMLInputElement","Element","Node","MutationObserver","Document","ShadowRoot","KeyboardEvent","requestAnimationFrame","cancelAnimationFrame"] as const) Object.defineProperty(globalThis,name,{value:dom.window[name],configurable:true});
Object.defineProperty(globalThis,"getComputedStyle",{value:dom.window.getComputedStyle,configurable:true});
const i18n=createInstance();
const common=JSON.parse(fs.readFileSync(new URL("../src/i18n/locales/en/common.json",import.meta.url),"utf8"));
const models=JSON.parse(fs.readFileSync(new URL("../src/i18n/locales/en/models.json",import.meta.url),"utf8"));
await i18n.use(initReactI18next).init({lng:"en",resources:{en:{common,models}},defaultNS:"common",interpolation:{escapeValue:false}});
const {render,screen,cleanup,waitFor,act}=await import("@testing-library/react");
const userEvent=(await import("@testing-library/user-event")).default;
const {api}=await import("../src/api.ts");
const {RelatedDeletionOptions,useRelatedDeletion}=await import("../src/components/RelatedDeletionOptions.tsx");
import type {RelatedDeletionPreview} from "../src/relatedDeletion";
const empty:RelatedDeletionPreview={related_deployments:[],eligible_ids:[],limit:100,can_delete:true,can_delete_with_related:false};
const mixed:RelatedDeletionPreview={related_deployments:[{id:3,name:"stopped-three",state:"stopped",instance_count:0,can_delete:true},{id:4,name:"running-four",state:"active",instance_count:0,can_delete:false,reason_code:"RELATED_DEPLOYMENT_NOT_STOPPED"}],eligible_ids:[3],limit:100,can_delete:true,can_delete_with_related:true};
const original={modelDeletionPreview:api.modelDeletionPreview,nodeDeletionPreview:api.nodeDeletionPreview};
beforeEach(()=>{api.modelDeletionPreview=async()=>empty;api.nodeDeletionPreview=async()=>empty;});
afterEach(()=>{cleanup();Object.assign(api,original);});after(()=>dom.window.close());
function Harness({id,kind="model"}:{id:number|string|null;kind?:"model"|"node"}){
 const state=useRelatedDeletion(kind,id);
 return <><RelatedDeletionOptions state={state}/><button disabled={!state.canDelete}>Delete confirmed</button><output>{JSON.stringify(state.selectedIDs)}</output></>;
}
function show(id:number|string|null=1,kind:"model"|"node"="model"){return render(<I18nextProvider i18n={i18n}><Harness id={id} kind={kind}/></I18nextProvider>);}
test("loading blocks deletion until the preview is known; empty has no related choice",async()=>{
 let complete!:(p:RelatedDeletionPreview)=>void;api.modelDeletionPreview=()=>new Promise(r=>{complete=r;});show();
 assert.equal((screen.getByRole("button",{name:"Delete confirmed"}) as HTMLButtonElement).disabled,true);assert.ok(screen.getByText(models.relatedDeletion.loading));
 await act(async()=>complete(empty));await waitFor(()=>assert.equal((screen.getByRole("button",{name:"Delete confirmed"}) as HTMLButtonElement).disabled,false));assert.equal(screen.queryByRole("checkbox"),null);
});
test("failed preview keeps deletion blocked and retry uses the real loader",async()=>{
 let calls=0;api.modelDeletionPreview=async()=>{if(++calls===1)throw new Error("preview unavailable");return empty;};show();
 assert.ok(await screen.findByRole("alert"));assert.equal((screen.getByRole("button",{name:"Delete confirmed"}) as HTMLButtonElement).disabled,true);
 await userEvent.setup().click(screen.getByRole("button",{name:models.relatedDeletion.retry}));await waitFor(()=>assert.equal(calls,2));await waitFor(()=>assert.equal((screen.getByRole("button",{name:"Delete confirmed"}) as HTMLButtonElement).disabled,false));
});
test("keyboard explicitly selects only the server's eligible IDs",async()=>{
 api.modelDeletionPreview=async()=>mixed;show();const choice=await screen.findByRole("checkbox");assert.ok(screen.getByText("running-four"));assert.ok(screen.getByText(common.apiError.RELATED_DEPLOYMENT_NOT_STOPPED));
 choice.focus();await userEvent.setup().keyboard(" ");await waitFor(()=>assert.equal(screen.getByRole("status").textContent,"[3]"));
 await userEvent.setup().keyboard(" ");await waitFor(()=>assert.equal(screen.getByRole("status").textContent,"[]"));
});
test("server eligibility controls the model confirmation; blocked deployments are never selected",async()=>{
 api.modelDeletionPreview=async()=>({...mixed,can_delete:false,can_delete_with_related:false});show();await screen.findByText("stopped-three");
 assert.equal(screen.getByRole("checkbox").getAttribute("aria-disabled"),"true");assert.equal((screen.getByRole("button",{name:"Delete confirmed"}) as HTMLButtonElement).disabled,true);
});
test("late previews cannot authorize another target and selection resets",async()=>{
 let late!:(p:RelatedDeletionPreview)=>void;api.modelDeletionPreview=async(id)=>id===1?new Promise(r=>{late=r;}):empty;
 const ui=show(1);ui.rerender(<I18nextProvider i18n={i18n}><Harness id={2}/></I18nextProvider>);await waitFor(()=>assert.equal((screen.getByRole("button",{name:"Delete confirmed"}) as HTMLButtonElement).disabled,false));
 await act(async()=>late(mixed));assert.equal(screen.queryByText("stopped-three"),null);assert.equal(screen.queryByRole("checkbox"),null);
});
test("node previews use the node endpoint and preserve default removal without selecting deployments",async()=>{
 const ids:string[]=[];api.nodeDeletionPreview=async(id)=>{ids.push(id);return mixed;};show("node/one","node");await screen.findByText("stopped-three");assert.deepEqual(ids,["node/one"]);assert.equal(screen.getByRole("status").textContent,"[]");
});
