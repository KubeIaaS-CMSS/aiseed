import { createI18n, dom } from "./helpers/dom.ts";
import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
const { cleanup, render, screen, waitFor } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { api } = await import("../src/api.ts");
const { default: Card } = await import("../src/pages/settings/ContainerResourcePolicyCard.tsx");
const original = { settings:api.settings, putSetting:api.putSetting, me:api.me };
afterEach(() => { cleanup(); Object.assign(api,original); });
after(() => dom.window.close());
const { i18n } = await createI18n(["settings","common"],"en");
const mount = () => render(<I18nextProvider i18n={i18n}><Card /></I18nextProvider>);
function role(value:string) { api.me = (async () => ({id:1,username:value,role:value})) as typeof api.me; }

test("a missing policy displays unlimited defaults and saves the administrator's values",async () => {
 role("admin"); api.settings = async () => ({});
 const writes:unknown[]=[]; api.putSetting = async (key,value) => { writes.push({key,value}); return {status:"saved"}; };
 mount(); const user=userEvent.setup();
 const cpu=await screen.findByRole("spinbutton",{name:"CPU per card (cores)"});
 await waitFor(() => assert.equal((cpu as HTMLInputElement).disabled,false));
 await user.clear(cpu); await user.type(cpu,"2.5");
 const memory=screen.getByRole("spinbutton",{name:"Memory per card (GiB)"});
 await user.clear(memory); await user.type(memory,"8");
 await user.click(screen.getByRole("button",{name:"Save"}));
 await screen.findByText("Resource defaults saved");
 assert.deepEqual(writes,[{key:"container_resources",value:{cpu_per_card_millis:2500,memory_per_card_bytes:8*2**30}}]);
});

test("loading and an unreadable policy keep the controls disabled and retry reloads",async () => {
 role("admin"); let reject:(err:Error)=>void=()=>{};
 api.settings=()=>new Promise((_,fail)=>{reject=fail;});
 mount(); assert.ok(screen.getByRole("status"));
 assert.equal((screen.getByRole("button",{name:"Save"}) as HTMLButtonElement).disabled,true);
 reject(new Error("policy unavailable")); await screen.findByText("policy unavailable");
 api.settings=async()=>({container_resources:{cpu_per_card_millis:4000,memory_per_card_bytes:0}});
 await userEvent.setup().click(screen.getByRole("button",{name:"Retry"}));
 await waitFor(()=>assert.equal((screen.getByRole("spinbutton",{name:"CPU per card (cores)"}) as HTMLInputElement).value,"4"));
});

test("a member can read the policy but cannot edit or save it",async()=>{
 role("member"); api.settings=async()=>({container_resources:{cpu_per_card_millis:1000,memory_per_card_bytes:0}});
 api.putSetting=async()=>{assert.fail("member must not save");};
 mount(); const cpu=await screen.findByRole("spinbutton",{name:"CPU per card (cores)"});
 await waitFor(()=>assert.equal((cpu as HTMLInputElement).value,"1"));
 assert.equal((cpu as HTMLInputElement).disabled,true);
 assert.equal((screen.getByRole("button",{name:"Save"}) as HTMLButtonElement).disabled,true);
});
