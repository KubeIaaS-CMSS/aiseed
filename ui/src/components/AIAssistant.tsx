import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useOptionalAssistant, type AssistantSubject, type AssistantTask } from "../assistant/AssistantContext";
import { Button } from "./ui/button";
import { Tooltip } from "./ui/tooltip";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "./ui/dialog";
import { PlatformReasonField } from "./PlatformReasonField";

const zeronSize = { small: "xs", middle: "sm", large: "md" } as const;
const buttonVariant = { default: "tertiary", primary: "primary", link: "link", inline: "link", tertiary: "tertiary" } as const;

// AIAssistant is a one-click entry to the assistant: it starts task about
// subject in the resident side panel. The user writes no prompt; the server
// gathers the subject's context for the task. Outside the app shell (no
// assistant provided) it renders nothing rather than a dead button.
export default function AIAssistant({
  task,
  subject,
  buttonText,
  buttonType = "default",
  buttonSize = "middle",
  authorizeNodeDiagnostics = false,
}: {
  task: AssistantTask;
  subject: AssistantSubject;
  buttonText?: string;
  buttonType?: "default" | "primary" | "link" | "inline" | "tertiary";
  buttonSize?: "small" | "middle" | "large";
  authorizeNodeDiagnostics?: boolean;
}) {
  const { t } = useTranslation("ai");
  const { t: tc } = useTranslation("common");
  const assistant = useOptionalAssistant();
  const [reason, setReason] = useState("");
  const [diagnosticTarget, setDiagnosticTarget] = useState<string>();
  const label = buttonText || t(`task.${task}.action`);
  if (!assistant) return null;
  const target = authorizeNodeDiagnostics && task === "node.health" && subject.kind === "node" ? subject.uuid : undefined;
  const start = () => {
    if (!target) return assistant.start(task, subject);
    setReason("");
    setDiagnosticTarget(target);
  };
  // "inline" and "tertiary" always show the label; the others show
  // buttonText as given and keep the label as the accessible name.
  const labelled = buttonType === "inline" || buttonType === "tertiary";
  return (
    <><Tooltip content={t("tooltip")}>
      <Button variant={buttonVariant[buttonType]} size={zeronSize[buttonSize]} leadingIcon={ConsoleIcon.assistant} onClick={start} aria-label={labelled ? undefined : label}>
        {labelled ? label : buttonText ?? label}
      </Button>
    </Tooltip>
    {target && <Dialog open={diagnosticTarget === target} onOpenChange={(open) => { if (!open) setDiagnosticTarget(undefined); }}>
      <DialogContent closeButtonLabel={tc("actions.close")}>
        <DialogHeader><DialogTitle>{label} · {subject.label}</DialogTitle></DialogHeader>
        <form className="grid gap-4" onSubmit={(event) => {
          event.preventDefault();
          if (diagnosticTarget !== target || !reason.trim()) return;
          setDiagnosticTarget(undefined);
          assistant.start(task, subject, reason.trim());
          setReason("");
        }}>
          <PlatformReasonField value={reason} onChange={setReason} />
          <DialogFooter>
            <Button type="button" variant="ghost" onClick={() => setDiagnosticTarget(undefined)}>{tc("actions.cancel")}</Button>
            <Button type="submit" variant="primary" disabled={!reason.trim()}>{tc("actions.confirm")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>}</>
  );
}
