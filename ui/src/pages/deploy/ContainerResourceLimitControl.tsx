import { forwardRef, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { NumberInput } from "../../ui-kit/NumberInput";
import { OptionSelect } from "../../ui-kit/OptionSelect";

// These positions edit the wire value; the server resolves inheritance and
// validates the limit. No effective limit is inferred by this control.
const position = (value?: number) => value === -1 ? "unlimited" : value && value > 0 ? "limit" : "inherit";
export default forwardRef<HTMLInputElement, {
  value?: number; onChange?: (value: number | undefined) => void;
  label: string; scale: number; id?: string; disabled?: boolean;
}>(function ContainerResourceLimitControl({ value, onChange, label, scale, id, disabled }, ref) {
  const { t } = useTranslation("deploy");
  const [mode, setMode] = useState(position(value));
  useEffect(() => { if (value !== undefined) setMode(position(value)); }, [value]);
  return <div className="flex flex-wrap items-center gap-2">
    <OptionSelect aria-label={t("containerResources.mode", { resource: label })} disabled={disabled}
      value={mode} options={[
        { value: "inherit", label: t("containerResources.inherit") },
        { value: "unlimited", label: t("containerResources.unlimited") },
        { value: "limit", label: t("containerResources.specify") },
      ]} onChange={(next) => { setMode(next); onChange?.(next === "unlimited" ? -1 : next === "inherit" ? 0 : undefined); }} />
    {mode === "limit" && <NumberInput ref={ref} id={id} disabled={disabled} className="w-36"
      aria-label={label} value={value != null && value > 0 ? value / scale : null}
      onChange={(next) => onChange?.(next == null ? undefined : Math.round(next * scale))} />}
  </div>;
});
