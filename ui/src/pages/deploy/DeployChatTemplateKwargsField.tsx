import AlertCircleIcon from "@hugeicons/core-free-icons/AlertCircleIcon";
import { useId } from "react";
import { useTranslation } from "react-i18next";
import { isScalar } from "yaml";
import type { EvaluateResponse } from "../../api";
import { Button } from "../../components/ui/button";
import { DropdownContent, DropdownMenu, DropdownTrigger } from "../../components/ui/dropdown";
import { MenuItem } from "../../components/ui/menu-item";
import { Tooltip } from "../../components/ui/tooltip";
import { createHugeIcon } from "../../lib/huge-icon";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { message } from "../../ui-kit/feedback";
import { formatChatTemplateKwargs, parseChatTemplateKwargs } from "./chatTemplateKwargsText";

const HintIcon = createHugeIcon(AlertCircleIcon);

type Edit = { key: string; value: string | boolean } | { removeKeys: readonly string[] };
type Choice = Edit & { label: string };

function editObject(text: string, edit: Edit): string {
  const object = parseChatTemplateKwargs(text);

  // Copy source ranges so unrelated values retain their original number and string spellings.
  const keys = "key" in edit ? [edit.key] : edit.removeKeys;
  const properties = object.items.flatMap(({ key: name, value: entry }) => {
    if (!isScalar(name) || typeof name.value !== "string" || !name.range || !entry?.range) {
      throw new Error("expected a JSON property");
    }
    return keys.includes(name.value) ? [] : [text.slice(name.range[0], entry.range[1])];
  });
  if ("key" in edit) properties.push(`${JSON.stringify(edit.key)}: ${JSON.stringify(edit.value)}`);
  return properties.length ? formatChatTemplateKwargs(`{${properties.join(",")}}`) : "";
}

export function DeployChatTemplateKwargsHint() {
  const { t } = useTranslation("deploy");
  return (
    <Tooltip content={<div className="max-w-80 font-normal">{t("workbench.chatTemplateKwargs.hint")}</div>}>
      <button
        type="button"
        aria-label={t("workbench.chatTemplateKwargs.hintLabel")}
        className="ms-1 inline-flex size-4 cursor-help items-center justify-center rounded-full align-middle text-fg-subtle hover:text-fg-default focus-visible:ring-1 focus-visible:ring-focus-ring"
      >
        <HintIcon size={14} aria-hidden="true" />
      </button>
    </Tooltip>
  );
}

function Shortcut({
  label,
  descriptionId,
  choices,
  disabled,
  onSelect,
}: {
  label: string;
  descriptionId: string;
  choices: Choice[];
  disabled: boolean;
  onSelect: (choice: Choice) => void;
}) {
  return (
    <DropdownMenu>
      <DropdownTrigger render={
        <Button variant="tertiary" size="sm" trailingIcon={ConsoleIcon.chevronDown} disabled={disabled} aria-describedby={descriptionId}>
          {label}
        </Button>
      } />
      <DropdownContent>
        {choices.map((choice, index) => (
          <MenuItem
            key={"key" in choice ? `${choice.key}:${choice.value}` : "follow-model"}
            index={index}
            label={choice.label}
            onSelect={() => onSelect(choice)}
          />
        ))}
      </DropdownContent>
    </DropdownMenu>
  );
}

export default function DeployChatTemplateKwargsShortcuts({
  controls,
  getValue,
  onChange,
  disabled,
}: {
  controls: NonNullable<EvaluateResponse["chat_template_kwargs"]>;
  getValue: () => unknown;
  onChange: (value: string) => void;
  disabled: boolean;
}) {
  const { t } = useTranslation("deploy");
  const descriptionId = useId();
  const followModel = t("workbench.chatTemplateKwargs.followModel");
  const thinkingChoices: Choice[] = [
    { label: followModel, removeKeys: controls.thinking_keys },
    ...controls.thinking_keys.flatMap((key) => [
      { key, label: `${t("workbench.triStateOn")} · ${key}`, value: true },
      { key, label: `${t("workbench.triStateOff")} · ${key}`, value: false },
    ]),
  ];
  const effortChoices: Choice[] = [
    { label: followModel, removeKeys: ["reasoning_effort"] },
    ...controls.reasoning_effort_options.map((value) => ({ key: "reasoning_effort", label: value, value })),
  ];
  const apply = (edit: Edit) => {
    const raw = getValue();
    const text = typeof raw === "string" ? raw.trim() : "";
    try {
      onChange(editObject(text || "{}", edit));
    } catch {
      message.warning(t("workbench.chatTemplateKwargs.invalidJson"));
    }
  };

  return (
    <div className="deploy-chat-template-shortcuts">
      <Shortcut
        label={t("workbench.chatTemplateKwargs.enableThinking")}
        descriptionId={descriptionId}
        disabled={disabled}
        choices={thinkingChoices}
        onSelect={apply}
      />
      <Shortcut
        label={t("workbench.chatTemplateKwargs.reasoningEffort")}
        descriptionId={descriptionId}
        disabled={disabled}
        choices={effortChoices}
        onSelect={apply}
      />
      <span id={descriptionId} className="text-label text-fg-muted">
        {t("workbench.chatTemplateKwargs.shortcutsNote")}
      </span>
    </div>
  );
}
