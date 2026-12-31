// Advanced/expert parameter fold: dictionary fields not on the quick
// surface, the custom-args textarea, and the selected spec's residual
// template arguments (read-only).
import { Collapse, Form, Tag, Typography } from "antd";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { EngineParamSpec } from "../../api";
import { Button } from "../../components/ui/button";
import { Input } from "../../components/ui/input";
import { Textarea } from "../../components/ui/textarea";
import { Tooltip } from "../../components/ui/tooltip";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import DeployParamField from "./DeployParamField";
import { HelpTip } from "../../ui-kit/HelpTip";
import {
  customArgsFromRows,
  rowsFromCustomArgs,
  validateCustomArgRow,
  type CustomArgRow,
  type CustomArgValidation,
} from "./customArgs";

type Props = {
  advancedSpecs: EngineParamSpec[];
  manualCommand: boolean;
  templateArgs: string[];
};

export default function DeployAdvancedSection({
  advancedSpecs,
  manualCommand,
  templateArgs,
}: Props) {
  const { t } = useTranslation("deploy");
  const [customArgsError, setCustomArgsError] = useState<string>();
  return (
    <Collapse
      className="deploy-advanced-collapse"
      ghost
      items={[
        {
          key: "advanced",
          label: t("workbench.advanced.title"),
          forceRender: true,
          children: (
            <div className="deploy-advanced-content">
              {advancedSpecs.length > 0 && (
                <div className="deploy-resource-grid">
                  {advancedSpecs.map((spec) => (
                    <DeployParamField key={spec.key} spec={spec} />
                  ))}
                </div>
              )}
              <Form.Item
                label={t("advanced.customArgs")}
                name="extra_args"
                validateStatus={customArgsError ? "error" : undefined}
                help={customArgsError}
                rules={[{
                  validator: async () => {
                    if (customArgsError) throw new Error(customArgsError);
                  },
                }]}
                extra={<span className="inline-flex items-center gap-1">{t("launchConfig.extraArgsLine")}<HelpTip content={t("launchConfig.extraArgsHelp")} /></span>}
              >
                <CustomArgsEditor
                  disabled={manualCommand}
                  onValidityChange={setCustomArgsError}
                  t={t}
                />
              </Form.Item>
              {templateArgs.length > 0 && (
                <div className="deploy-template-args">
                  <Typography.Text strong>
                    {t("launchConfig.templateArgs")}
                  </Typography.Text>
                  <div className="deploy-template-args-list">
                    {templateArgs.map((arg, index) => (
                      <Tag key={`${index}-${arg}`}>{arg}</Tag>
                    ))}
                  </div>
                  <Typography.Text type="secondary">
                    {t("launchConfig.templateArgsHint")}
                  </Typography.Text>
                </div>
              )}
            </div>
          ),
        },
      ]}
    />
  );
}

function CustomArgsEditor({
  value,
  onChange,
  disabled,
  onValidityChange,
  t,
}: {
  value?: string;
  onChange?: (value: string) => void;
  disabled: boolean;
  onValidityChange: (message?: string) => void;
  t: (key: string, options?: Record<string, unknown>) => string;
}) {
  const [rows, setRows] = useState<CustomArgRow[]>(() => rowsFromCustomArgs(value));
  const rowsRef = useRef(rows);

  useEffect(() => {
    const next = String(value || "");
    if (next === customArgsFromRows(rowsRef.current)) return;
    const parsed = rowsFromCustomArgs(next);
    const lastRow = rowsRef.current[rowsRef.current.length - 1];
    if (lastRow && !lastRow.flag.trim() && !lastRow.value.trim()) {
      // An evaluation can move the preceding flag into a dictionary field and
      // clear extra_args while the user is starting the next row. Keep that
      // user-created empty row instead of making the add action disappear.
      parsed.push({ flag: "", value: "" });
    }
    rowsRef.current = parsed;
    setRows(parsed);
  }, [value]);

  const rowErrors = rows.map((row) => validateCustomArgRow(row));
  const firstError = rowErrors.findIndex(Boolean);
  const errorMessage = firstError < 0
    ? undefined
    : customArgErrorMessage(t, firstError + 1, rowErrors[firstError]!);

  useEffect(() => {
    onValidityChange(disabled ? undefined : errorMessage);
  }, [disabled, errorMessage, onValidityChange]);

  const updateRows = (next: CustomArgRow[]) => {
    const serialized = customArgsFromRows(next);
    rowsRef.current = next;
    setRows(next);
    if (next.every((row) => !validateCustomArgRow(row))) onChange?.(serialized);
  };
  const lastRow = rows[rows.length - 1];
  const lastRowError = rows.length > 0 ? validateCustomArgRow(lastRow!) : undefined;
  const canAddRow = rows.length === 0 || Boolean(
    lastRow &&
    (lastRow.flag.trim() || lastRow.value.trim()) &&
    !lastRowError,
  );

  return (
    <div className="deploy-custom-args-editor">
      <div className="deploy-custom-args-head" aria-hidden="true">
        <span className="text-fg-muted">{t("launchConfig.customArgsFlag")}</span>
        <span className="text-fg-muted">{t("launchConfig.customArgsValue")}</span>
        <span />
      </div>
      {rows.map((row, index) => (
        <div className="deploy-custom-args-row" key={`custom-arg-${index}`}>
          <Input
            aria-label={`${t("launchConfig.customArgsFlag")} ${index + 1}`}
            value={row.flag}
            disabled={disabled}
            placeholder="--parameter-name"
            aria-invalid={Boolean(rowErrors[index] === "missing_flag" || rowErrors[index] === "invalid_flag")}
            onChange={(event) => {
              const next = rows.slice();
              next[index] = { ...row, flag: event.target.value };
              updateRows(next);
            }}
          />
          <Textarea
            aria-label={`${t("launchConfig.customArgsValue")} ${index + 1}`}
            value={row.value}
            disabled={disabled}
            rows={1}
            className="deploy-custom-args-value"
            aria-invalid={Boolean(rowErrors[index] === "unquoted_value" || rowErrors[index] === "invalid_value")}
            onChange={(event) => {
              const next = rows.slice();
              next[index] = { ...row, value: event.target.value };
              updateRows(next);
            }}
          />
          <Tooltip content={t("launchConfig.deleteCustomArg")}>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              iconOnly
              className="text-fg-danger hover:text-fg-danger"
              disabled={disabled}
              aria-label={`${t("launchConfig.deleteCustomArg")} ${index + 1}`}
              onClick={() => updateRows(rows.filter((_, rowIndex) => rowIndex !== index))}
            >
              <ConsoleIcon.delete />
            </Button>
          </Tooltip>
        </div>
      ))}
      <Button
        type="button"
        variant="secondary"
        dashed
        leadingIcon={ConsoleIcon.add}
        aria-label={t("launchConfig.addCustomArg")}
        disabled={disabled || !canAddRow}
        onClick={() => updateRows([...rows, { flag: "", value: "" }])}
      >
        {t("launchConfig.addCustomArg")}
      </Button>
    </div>
  );
}

function customArgErrorMessage(
  t: (key: string, options?: Record<string, unknown>) => string,
  index: number,
  error: CustomArgValidation,
): string {
  const keys: Record<CustomArgValidation, string> = {
    missing_flag: "launchConfig.customArgsMissingFlag",
    invalid_flag: "launchConfig.customArgsInvalidFlag",
    unquoted_value: "launchConfig.customArgsUnquotedValue",
    invalid_value: "launchConfig.customArgsInvalidValue",
  };
  return t(keys[error], { index });
}
