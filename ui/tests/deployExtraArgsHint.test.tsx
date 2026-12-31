import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";
import type { FormInstance } from "antd";

const en = await createI18n(["deploy"], "en");
const zh = await createI18n(["deploy"], "zh");
const { act, cleanup, fireEvent, render, screen, waitFor } = await import("@testing-library/react");
const { default: userEvent } = await import("@testing-library/user-event");
const { Form } = await import("antd");
const { default: DeployAdvancedSection } = await import("../src/pages/deploy/DeployAdvancedSection.tsx");

afterEach(() => cleanup());

const mount = (i18n: typeof en.i18n) => {
  let mountedForm: FormInstance | undefined;
  const Harness = () => {
    const [form] = Form.useForm();
    mountedForm = form;
    return (
      <I18nextProvider i18n={i18n}>
        <Form form={form}>
          <DeployAdvancedSection advancedSpecs={[]} manualCommand={false} templateArgs={[]} />
        </Form>
      </I18nextProvider>
    );
  };
  const view = render(<Harness />);
  return { ...view, form: mountedForm as FormInstance };
};

// The field's help mark explains how dictionary parameters are reconciled with
// structured form fields. Shell quoting remains covered by customArgs.test.ts.
test("the custom-args help explains dictionary field reconciliation", async () => {
  mount(en.i18n);
  assert.ok(screen.getByText("Add extra engine arguments for startup options not provided by the deployment form."));
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: /Advanced performance tuning/ }));
  await user.hover(await screen.findByRole("button", { name: "More information" }));
  const tip = await screen.findByRole("tooltip");
  assert.match(tip.textContent ?? "", /no explicit field value/i);
  assert.match(tip.textContent ?? "", /duplicate row is removed/);
  assert.match(tip.textContent ?? "", /reports a conflict/);
  assert.doesNotMatch(tip.textContent ?? "", /single quotes/i);
  assert.doesNotMatch(tip.textContent ?? "", /--compilation-config/);
});

test("the dictionary reconciliation help is shipped in Chinese", async () => {
  mount(zh.i18n);
  assert.ok(screen.getByText(/添加额外的引擎参数，补充部署表单未提供的启动选项/));
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: /高级性能调优/ }));
  await user.hover(await screen.findByRole("button", { name: "说明" }));
  const tip = await screen.findByRole("tooltip");
  assert.match(tip.textContent ?? "", /没有显式值时/);
  assert.match(tip.textContent ?? "", /重复声明/);
  assert.match(tip.textContent ?? "", /冲突错误/);
  assert.doesNotMatch(tip.textContent ?? "", /单引号/);
  assert.doesNotMatch(tip.textContent ?? "", /--compilation-config/);
});

test("custom arguments use ordered flag and value rows while keeping the string wire field", async () => {
  const { form } = mount(en.i18n);
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: /Advanced performance tuning/ }));

  await user.click(screen.getByRole("button", { name: "Add argument" }));
  const addArgument = screen.getByRole("button", { name: "Add argument" }) as HTMLButtonElement;
  assert.equal(addArgument.disabled, true);
  assert.equal(screen.getByRole("textbox", { name: "Value 1" }).getAttribute("placeholder"), null);
  await user.type(screen.getByRole("textbox", { name: "Parameter 1" }), "--enable-expert-parallel");
  assert.equal(form.getFieldValue("extra_args"), "--enable-expert-parallel");
  assert.equal(addArgument.disabled, false);

  await user.click(screen.getByRole("button", { name: "Add argument" }));
  await user.type(screen.getByRole("textbox", { name: "Parameter 2" }), "--additional-config");
  fireEvent.change(screen.getByRole("textbox", { name: "Value 2" }), {
    target: { value: `'{"combine_quant_mode":4}'` },
  });
  assert.equal(
    form.getFieldValue("extra_args"),
    `--enable-expert-parallel
--additional-config '{"combine_quant_mode":4}'`,
  );

  await user.click(screen.getByRole("button", { name: "Delete argument 1" }));
  assert.equal(form.getFieldValue("extra_args"), `--additional-config '{"combine_quant_mode":4}'`);
});

test("an evaluation clearing a moved flag keeps a newly added empty row", async () => {
  const { form } = mount(en.i18n);
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: /Advanced performance tuning/ }));
  await user.click(screen.getByRole("button", { name: "Add argument" }));
  await user.type(screen.getByRole("textbox", { name: "Parameter 1" }), "--enable-expert-parallel");
  await user.click(screen.getByRole("button", { name: "Add argument" }));
  assert.ok(screen.getByRole("textbox", { name: "Parameter 2" }));

  act(() => form.setFieldValue("extra_args", ""));
  await waitFor(() => assert.ok(screen.getByRole("textbox", { name: "Parameter 1" })));
  assert.equal(screen.queryByRole("textbox", { name: "Parameter 2" }), null);
});

test("normalizing existing argument spacing keeps a newly added third row", async () => {
  const { form } = mount(en.i18n);
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: /Advanced performance tuning/ }));

  await user.click(screen.getByRole("button", { name: "Add argument" }));
  await user.type(screen.getByRole("textbox", { name: "Parameter 1" }), "--tensor-parallel-size");
  await user.type(screen.getByRole("textbox", { name: "Value 1" }), "3");
  await user.click(screen.getByRole("button", { name: "Add argument" }));
  await user.type(screen.getByRole("textbox", { name: "Parameter 2" }), "--pipeline-parallel-size");
  await user.type(screen.getByRole("textbox", { name: "Value 2" }), "2");
  await user.click(screen.getByRole("button", { name: "Add argument" }));
  assert.ok(screen.getByRole("textbox", { name: "Parameter 3" }));

  act(() => form.setFieldValue("extra_args", "--tensor-parallel-size 3 --pipeline-parallel-size 2"));
  await waitFor(() => assert.ok(screen.getByRole("textbox", { name: "Parameter 3" })));
});

test("ambiguous names and unquoted spaced values are shown as errors and block submit", async () => {
  const { form } = mount(en.i18n);
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: /Advanced performance tuning/ }));
  await user.click(screen.getByRole("button", { name: "Add argument" }));
  await user.type(screen.getByRole("textbox", { name: "Parameter 1" }), "--tensor-parallel-size 3");

  await screen.findByText(/cannot contain spaces/);
  assert.equal((screen.getByRole("button", { name: "Add argument" }) as HTMLButtonElement).disabled, true);
  await assert.rejects(form.validateFields(["extra_args"]));
});

test("a parameter name without a dash stays local and does not become the previous value", async () => {
  const { form } = mount(en.i18n);
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: /Advanced performance tuning/ }));
  await user.click(screen.getByRole("button", { name: "Add argument" }));
  await user.type(screen.getByRole("textbox", { name: "Parameter 1" }), "--tensor-parallel-size");
  await user.click(screen.getByRole("button", { name: "Add argument" }));
  await user.type(screen.getByRole("textbox", { name: "Parameter 2" }), "ss");

  await screen.findByText(/must start with a hyphen/);
  assert.equal(form.getFieldValue("extra_args"), "--tensor-parallel-size");
  assert.equal((screen.getByRole("textbox", { name: "Value 1" }) as HTMLTextAreaElement).value, "");
});
