import { useTranslation } from "react-i18next";
import { Input } from "./ui/input";

export function PlatformReasonField({ value, onChange, disabled }: {
  value: string;
  onChange: (value: string) => void;
  disabled?: boolean;
}) {
  const { t } = useTranslation("tenant");
  return <label className="grid gap-1">
    {t("management.accessReason")}
    <Input value={value} onChange={(event) => onChange(event.target.value)} disabled={disabled} required />
  </label>;
}
