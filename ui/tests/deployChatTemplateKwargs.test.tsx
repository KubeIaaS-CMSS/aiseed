import "./helpers/dom.ts";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";
import type { EngineProfile, EvaluateResponse } from "../src/api";

const { cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const { default: userEvent } = await import("@testing-library/user-event");
const { Form } = await import("antd");
const { default: DeployModelStep } = await import("../src/pages/deploy/DeployModelStep");
const { default: useDeployEvaluation } = await import("../src/pages/deploy/useDeployEvaluation");
const { buildPayload, draftToFormValues } = await import("../src/pages/deploy/deployHelpers");
const { api } = await import("../src/api");
const { i18n } = await createI18n(["deploy"]);
const originalEvaluate = api.evaluate;
afterEach(() => {
  cleanup();
  api.evaluate = originalEvaluate;
});

const field = "default_chat_template_kwargs";
const launchHelp = "Maps to the --default-chat-template-kwargs flag (vLLM / SGLang).";
const profile = {
  name: "vllm",
  param_specs: [{
    key: field,
    flag: "--default-chat-template-kwargs",
    label: { en: "Chat Template Params" },
    help: { en: launchHelp },
    type: "json",
    control: "json",
    group: "model",
    engines: ["vllm"],
  }],
} as EngineProfile;
const shortcuts = {
  thinking_keys: ["enable_thinking"],
  reasoning_effort_options: ["low", "medium", "high"],
};

function editor(
  controls?: EvaluateResponse["chat_template_kwargs"],
  initialValues = { [field]: '{"custom":{"scale":0.5,"count":9007199254740993},"enable_thinking":true}' } as Record<string, unknown>,
) {
  return (
    <I18nextProvider i18n={i18n}>
      <Form initialValues={initialValues}>
        <DeployModelStep engine="vllm" profile={profile} chatTemplateKwargs={controls} />
      </Form>
    </I18nextProvider>
  );
}

test("the thinking shortcut only edits enable_thinking", async () => {
  const user = userEvent.setup();
  render(editor(shortcuts, { [field]: '{"custom":{"scale":0.5,"count":9007199254740993},"thinking":true,"enable_thinking":true}' }));
  const box = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Chat Template Params" });
  await user.tab();
  assert.equal(document.activeElement, screen.getByRole("button", { name: /Enable Thinking/ }));
  await user.keyboard("{Enter}");
  const off = await screen.findByRole("menuitem", { name: "Off · enable_thinking" });
  assert.deepEqual(screen.getAllByRole("menuitem").map((item) => item.textContent?.trim()), [
    "Follow model default", "On · enable_thinking", "Off · enable_thinking",
  ]);
  await user.click(off);
  await waitFor(() => {
    assert.match(box.value, /\n    "count": 9007199254740993/);
    const object = JSON.parse(box.value);
    assert.equal(object.custom.scale, 0.5);
    assert.equal(object.enable_thinking, false);
    assert.equal(object.thinking, true);
  });
  await user.click(screen.getByRole("button", { name: /Default Reasoning Effort/ }));
  const effortMenu = await screen.findByRole("menu");
  assert.equal(within(effortMenu).queryByText(/Common examples/), null);
  await user.click(within(effortMenu).getByRole("menuitem", { name: "medium" }));
  await waitFor(() => assert.equal(JSON.parse(box.value).reasoning_effort, "medium"));
});

test("both shortcuts appear whenever the JSON field is available", () => {
  const { rerender } = render(editor());
  assert.equal(screen.queryByRole("textbox", { name: "Chat Template Params" }), null);
  rerender(editor(shortcuts));
  const box = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Chat Template Params" });
  const label = box.labels?.[0];
  const note = screen.getByText("Common examples. Check which keys and values the model’s template supports.");
  assert.equal(label?.textContent, "Chat Template Params");
  for (const name of ["Enable Thinking", "Default Reasoning Effort"]) {
    const button = screen.getByRole("button", { name });
    assert.equal(button.getAttribute("aria-describedby"), note.id);
    assert.ok(label!.compareDocumentPosition(button) & Node.DOCUMENT_POSITION_FOLLOWING);
    assert.ok(button.compareDocumentPosition(box) & Node.DOCUMENT_POSITION_FOLLOWING);
  }
});

test("each shortcut offers one model default that removes its keys", async () => {
  const user = userEvent.setup();
  render(editor(shortcuts));
  const box = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Chat Template Params" });
  const thinking = screen.getByRole("button", { name: "Enable Thinking" });
  const effort = screen.getByRole("button", { name: "Default Reasoning Effort" });
  await user.click(thinking);
  await user.click(await screen.findByRole("menuitem", { name: "Off · enable_thinking" }));
  await user.click(effort);
  await user.click(await screen.findByRole("menuitem", { name: "high" }));

  await user.click(thinking);
  await user.click(await screen.findByRole("menuitem", { name: /Follow model default/ }));
  assert.deepEqual(Object.keys(JSON.parse(box.value)).sort(), ["custom", "reasoning_effort"]);

  await user.click(effort);
  await user.click(await screen.findByRole("menuitem", { name: /Follow model default/ }));
  assert.deepEqual(Object.keys(JSON.parse(box.value)), ["custom"]);
  assert.match(box.value, /"count": 9007199254740993/);
});

test("hovering over the launch parameter help explains the model template variables", async () => {
  const user = userEvent.setup();
  render(editor(shortcuts));
  const help = screen.getByText(launchHelp);
  const trigger = screen.getByRole("button", { name: "About chat template parameters" });
  assert.ok(help.contains(trigger));
  assert.equal(screen.queryByRole("tooltip"), null);
  await user.hover(trigger);
  assert.match((await screen.findByRole("tooltip")).textContent ?? "", /model’s Jinja chat template/);
});

const compact = '{"custom":[9007199254740993,1.234567890123456789e-30],"thinking":true}';
const indented = '{\n  "custom": [\n    9007199254740993,\n    1.234567890123456789e-30\n  ],\n  "thinking": true\n}';

test("the reopened draft displays stored JSON with two-space indentation and intact numbers", () => {
  const draft = draftToFormValues({ engine: "vllm", quick_params: { [field]: compact } }, profile);
  render(editor(shortcuts, draft));
  assert.equal(screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Chat Template Params" }).value, indented);
});

function EvaluatedEditor({ applyDefaults = true, fallbackImage = "vllm:latest", useEvaluatedControls = false, onSubmit }: {
  applyDefaults?: boolean;
  fallbackImage?: string;
  useEvaluatedControls?: boolean;
  onSubmit?: (payload: Record<string, unknown>) => void;
}) {
  const [form] = Form.useForm();
  const signal = Form.useWatch([], { form, preserve: true });
  const evaluation = useDeployEvaluation({
    form,
    signal,
    buildPayload: () => ({
      ...buildPayload(form.getFieldsValue(true), profile).payload,
      ...(!applyDefaults ? { deployment_id: 1 } : {}),
    }),
    translate: (key, options) => i18n.t(key, { ns: "common", ...options }),
    applyFormValues: () => applyDefaults,
  });
  return (
    <Form form={form} initialValues={{ engine: "vllm", image: "vllm:v0.30.0" }} onValuesChange={evaluation.noteDraftChanged}>
      <DeployModelStep engine="vllm" profile={profile} chatTemplateKwargs={useEvaluatedControls ? evaluation.result?.chat_template_kwargs : form.getFieldValue("image") === fallbackImage ? undefined : shortcuts} />
      <Form.Item name="extra_args" label="Custom arguments"><input /></Form.Item>
      <button type="button" onClick={() => form.setFieldValue("image", fallbackImage)}>Switch image</button>
      <button type="button" onClick={() => form.setFieldValue("image", "vllm:v0.30.0")}>Restore image</button>
      <button type="button" onClick={() => form.setFieldValue("model_id", 2)}>Use non-chat model</button>
      <button type="button" onClick={() => form.setFieldValue("model_id", 3)}>Use another chat model</button>
      <button type="button" onClick={() => form.setFieldsValue({ command_mode: "manual", container_cmd: "exec vllm serve /model" })}>Use manual command</button>
      <button type="button" onClick={() => form.setFieldsValue({ command_mode: "engine", container_cmd: undefined })}>Return to form</button>
      {onSubmit && (
        <button type="button" disabled={evaluation.evaluating || !!evaluation.error || !evaluation.result}
          onClick={() => onSubmit(buildPayload(form.getFieldsValue(true), profile).payload)}>Deploy</button>
      )}
      <output aria-label="Completed evaluations">{evaluation.responseSeq}</output>
    </Form>
  );
}

for (const [source, label] of [["extra_args", "Custom Arguments"], ["template_args", "the inference template"]]) {
  test(`a raw chat template conflict identifies ${label} beside the field`, async () => {
    const flag = "--default-chat-template-kwargs.thinking";
    api.evaluate = async (request) => request.quick_params?.[field] === '{"enable_thinking":true}'
      ? {
        ok: false,
        chat_template_kwargs: shortcuts,
        errors: [{
          field,
          code: "LAUNCH_CONFIG_CONFLICT",
          params: { key: field, flag, field_value: request.quick_params[field], source, reason: "raw_chat_template_arg" },
        }],
      } as EvaluateResponse
      : { ok: true, chat_template_kwargs: shortcuts } as EvaluateResponse;
    render(<I18nextProvider i18n={i18n}><EvaluatedEditor /></I18nextProvider>);
    const box = screen.getByRole("textbox", { name: "Chat Template Params" });
    fireEvent.change(box, { target: { value: '{"enable_thinking":true}' } });
    const message = await screen.findByText((text) => text.startsWith(`Chat template parameters conflict with ${flag} in ${label}.`));
    assert.ok(box.closest(".ant-form-item")?.contains(message));
  });
}

test("editing moves the custom chat option and keeps other arguments", async () => {
  const submitted: Record<string, unknown>[] = [];
  const raw = `--trust-remote-code --default-chat-template-kwargs '{"enable_thinking":true}'`;
  api.evaluate = async (request) => {
    if (request.extra_args === raw) {
      return {
        ok: true,
        chat_template_kwargs: shortcuts,
        form_values: { [field]: '{"enable_thinking":true}', extra_args: "--trust-remote-code" },
        moved: [{ key: field, source: "extra_args" }],
      } as EvaluateResponse;
    }
    return { ok: true, chat_template_kwargs: request.quick_params?.[field] ? shortcuts : undefined } as EvaluateResponse;
  };
  render(<I18nextProvider i18n={i18n}><EvaluatedEditor applyDefaults={false} useEvaluatedControls onSubmit={(payload) => submitted.push(payload)} /></I18nextProvider>);
  const custom = screen.getByRole<HTMLInputElement>("textbox", { name: "Custom arguments" });
  const deploy = screen.getByRole<HTMLButtonElement>("button", { name: "Deploy" });
  const user = userEvent.setup({ delay: null });
  await user.click(custom);
  fireEvent.change(custom, { target: { value: raw } });
  const box = await screen.findByRole<HTMLTextAreaElement>("textbox", { name: "Chat Template Params" });
  assert.ok(deploy.disabled);
  assert.equal(custom.value, raw);
  await user.tab();
  await waitFor(() => assert.equal(deploy.disabled, false));
  assert.deepEqual(JSON.parse(box.value), { enable_thinking: true });
  assert.equal(custom.value, "--trust-remote-code");
  await user.click(deploy);
  assert.equal(submitted[0]?.extra_args, "--trust-remote-code");
  const quick = submitted[0]?.quick_params as Record<string, string>;
  assert.deepEqual(JSON.parse(quick[field]), { enable_thinking: true });
});

test("a chat model keeps its controls and draft across image switches and invalid custom arguments", async () => {
  api.evaluate = async (request) => request.extra_args === "--foo '"
    ? { ok: false, chat_template_kwargs: shortcuts, errors: [{ field: "extra_args", code: "EXTRA_ARGS_INVALID" }] } as EvaluateResponse
    : { ok: true, chat_template_kwargs: shortcuts } as EvaluateResponse;
  render(<I18nextProvider i18n={i18n}><EvaluatedEditor useEvaluatedControls fallbackImage="vllm:latest" /></I18nextProvider>);
  const box = await screen.findByRole<HTMLTextAreaElement>("textbox", { name: "Chat Template Params" });
  fireEvent.change(box, { target: { value: '{"enable_thinking":true}' } });
  const custom = screen.getByRole<HTMLInputElement>("textbox", { name: "Custom arguments" });
  const responses = screen.getByLabelText("Completed evaluations");
  const previous = responses.textContent;
  fireEvent.change(custom, { target: { value: "--foo '" } });
  await waitFor(() => assert.ok(responses.textContent !== previous));
  assert.equal(screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Chat Template Params" }).value, '{"enable_thinking":true}');
  const beforeSwitch = responses.textContent;
  fireEvent.click(screen.getByRole("button", { name: "Switch image" }));
  await waitFor(() => assert.ok(responses.textContent !== beforeSwitch));
  assert.equal(screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Chat Template Params" }).value, '{"enable_thinking":true}');
  assert.ok(screen.getByRole("button", { name: "Enable Thinking" }));
  assert.ok(screen.getByRole("button", { name: "Default Reasoning Effort" }));
  const beforeRestore = responses.textContent;
  fireEvent.click(screen.getByRole("button", { name: "Restore image" }));
  await waitFor(() => assert.ok(responses.textContent !== beforeRestore));
  assert.equal(box.value, '{"enable_thinking":true}');
});

test("switching to a model without chat clears unfinished chat template JSON", async () => {
  const requests: Array<{ model?: number; typed?: unknown }> = [];
  api.evaluate = async (request) => {
    const typed = request.quick_params?.[field];
    requests.push({ model: request.model_id, typed });
    if (request.model_id === 2) {
      return { ok: true, form_values: { [field]: null, extra_args: request.extra_args } } as EvaluateResponse;
    }
    if (typed === "{") {
      return { ok: false, chat_template_kwargs: shortcuts, errors: [{ field, code: "QUICK_PARAM_JSON_OBJECT_REQUIRED" }] } as EvaluateResponse;
    }
    return { ok: true, chat_template_kwargs: shortcuts } as EvaluateResponse;
  };
  render(<I18nextProvider i18n={i18n}><EvaluatedEditor applyDefaults={false} useEvaluatedControls /></I18nextProvider>);
  const custom = screen.getByRole<HTMLInputElement>("textbox", { name: "Custom arguments" });
  fireEvent.change(custom, { target: { value: "--trust-remote-code" } });
  fireEvent.change(await screen.findByRole("textbox", { name: "Chat Template Params" }), { target: { value: "{" } });
  await screen.findByText("Chat template parameters must be a JSON object.");

  fireEvent.click(screen.getByRole("button", { name: "Use non-chat model" }));
  await waitFor(() => assert.deepEqual(requests.at(-1), { model: 2, typed: undefined }));
  assert.equal(screen.queryByRole("textbox", { name: "Chat Template Params" }), null);
  assert.equal(screen.queryByRole("button", { name: "Enable Thinking" }), null);
  assert.equal(screen.queryByRole("button", { name: "Default Reasoning Effort" }), null);
  assert.equal(screen.queryByText("Chat template parameters must be a JSON object."), null);
  assert.equal(custom.value, "--trust-remote-code");
});

test("an argument error clears only the hidden chat template draft on a model switch", async () => {
  const requests: Array<{ model?: number; typed?: unknown; extra?: string }> = [];
  const malformed = "--foo '";
  api.evaluate = async (request) => {
    const typed = request.quick_params?.[field];
    requests.push({ model: request.model_id, typed, extra: request.extra_args });
    const visible = request.model_id !== 2;
    if (request.extra_args === malformed) {
      return {
        ok: false,
        chat_template_kwargs: visible ? shortcuts : undefined,
        form_values: !visible && typed !== undefined ? { [field]: null } : undefined,
        errors: [{ field: "extra_args", code: "EXTRA_ARGS_INVALID" }],
      } as EvaluateResponse;
    }
    return {
      ok: true,
      chat_template_kwargs: shortcuts,
      form_values: { extra_args: request.extra_args ?? "", [field]: typed },
    } as EvaluateResponse;
  };
  render(<I18nextProvider i18n={i18n}><EvaluatedEditor useEvaluatedControls /></I18nextProvider>);
  const box = await screen.findByRole("textbox", { name: "Chat Template Params" });
  fireEvent.change(box, { target: { value: '{"enable_thinking":true}' } });
  const custom = screen.getByRole<HTMLInputElement>("textbox", { name: "Custom arguments" });
  fireEvent.change(custom, { target: { value: malformed } });
  fireEvent.click(screen.getByRole("button", { name: "Use non-chat model" }));
  await waitFor(() => assert.deepEqual(requests.at(-1), { model: 2, typed: undefined, extra: malformed }));
  assert.equal(screen.queryByRole("textbox", { name: "Chat Template Params" }), null);
  assert.equal(custom.value, malformed);

  fireEvent.click(screen.getByRole("button", { name: "Use another chat model" }));
  const reopened = await screen.findByRole<HTMLTextAreaElement>("textbox", { name: "Chat Template Params" });
  assert.equal(reopened.value, "");
  assert.equal(custom.value, malformed);
});

test("manual mode disables chat template controls and keeps the draft for form mode", async () => {
  const requests: Array<{ mode?: string; typed?: unknown }> = [];
  api.evaluate = async (request) => {
    const typed = request.quick_params?.[field];
    requests.push({ mode: request.container_overrides?.command_mode, typed });
    if (typed === "{") {
      return { ok: false, errors: [{ field, code: "QUICK_PARAM_JSON_OBJECT_REQUIRED" }] } as EvaluateResponse;
    }
    return { ok: true, chat_template_kwargs: shortcuts } as EvaluateResponse;
  };
  render(<I18nextProvider i18n={i18n}><EvaluatedEditor /></I18nextProvider>);
  const box = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Chat Template Params" });
  fireEvent.change(box, { target: { value: "{" } });
  await screen.findByText("Chat template parameters must be a JSON object.");

  fireEvent.click(screen.getByRole("button", { name: "Use manual command" }));
  await waitFor(() => assert.deepEqual(requests.at(-1), { mode: "manual", typed: undefined }));
  assert.equal(box.value, "{");
  assert.ok(box.disabled);
  for (const name of ["Enable Thinking", "Default Reasoning Effort"]) {
    assert.ok(screen.getByRole<HTMLButtonElement>("button", { name }).disabled);
  }
  await waitFor(() => assert.ok(!screen.queryByText("Chat template parameters must be a JSON object.")));

  fireEvent.click(screen.getByRole("button", { name: "Return to form" }));
  assert.equal(box.disabled, false);
  assert.equal(box.value, "{");
  await screen.findByText("Chat template parameters must be a JSON object.");
});

test("evaluation indents template defaults, preserves equivalent edited text and leaves rejected JSON in the field", async () => {
  const requests: unknown[] = [];
  api.evaluate = async (request) => {
    const stated = request.quick_params?.[field];
    requests.push(stated);
    if (stated === "{") {
      return { ok: false, errors: [{ field, code: "QUICK_PARAM_JSON_OBJECT_REQUIRED" }] } as EvaluateResponse;
    }
    return { ok: true, form_values: { [field]: compact }, effective_params: { [field]: compact } } as EvaluateResponse;
  };
  render(<I18nextProvider i18n={i18n}><EvaluatedEditor /></I18nextProvider>);
  const box = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Chat Template Params" });
  const evaluated = screen.getByLabelText("Completed evaluations");
  await waitFor(() => assert.equal(box.value, indented));
  await waitFor(() => assert.equal(evaluated.textContent, "2"));
  assert.deepEqual(requests, [undefined, undefined], "a formatted template value remains a default");

  const typed = '{\n    "thinking": true,\n    "custom": [9007199254740993, 1.234567890123456789e-30]\n}';
  fireEvent.change(box, { target: { value: typed } });
  await waitFor(() => assert.equal(evaluated.textContent, "3"));
  assert.equal(requests.at(-1), typed);
  assert.equal(box.value, typed);

  fireEvent.change(box, { target: { value: typed.replace("9007199254740993", "9007199254740992") } });
  await waitFor(() => assert.equal(box.value, indented));

  fireEvent.change(box, { target: { value: "{" } });
  await screen.findByText("Chat template parameters must be a JSON object.");
  assert.equal(box.value, "{");
});
