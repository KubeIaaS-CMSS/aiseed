import type { AriaAttributes } from "react";
import dayjs from "dayjs";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import type { ApiKeyExpiryPolicy } from "../../api/apikeys";
import { Input } from "../../components/ui/input";
import { RadioGroup, RadioItem } from "../../components/ui/radio-group";

export type TokenExpiry = { mode: "none" | "date"; date?: string };
export type TokenExpiryRange = { minimum: number; maximum: number };

export function tokenExpiryRange(policy?: ApiKeyExpiryPolicy): TokenExpiryRange | undefined {
  const minimum = Date.parse(policy?.min_exclusive ?? "");
  const maximum = Date.parse(policy?.max_inclusive ?? "");
  return Number.isFinite(minimum) && Number.isFinite(maximum) && minimum < maximum ? { minimum, maximum } : undefined;
}

export function defaultTokenExpiry({ minimum }: TokenExpiryRange): TokenExpiry {
  return { mode: "date", date: dayjs(minimum).format("YYYY-MM-DD") };
}

export function hasTokenExpiryDate(range: TokenExpiryRange): boolean {
  return tokenExpiryProblem(defaultTokenExpiry(range).date, range) === undefined;
}

function expiryDeadline(date: string) {
  return dayjs(date).add(1, "day").startOf("day");
}

export function expiryTimestamp(value?: TokenExpiry): string | undefined {
  return value?.mode === "date" && value.date ? expiryDeadline(value.date).toISOString() : undefined;
}

export function tokenExpiryRule(range: TokenExpiryRange, t: TFunction<"apikeys">) {
  return {
    async validator(_: unknown, value?: TokenExpiry) {
      if (value?.mode !== "date") return;
      const problem = tokenExpiryProblem(value.date, range);
      if (problem) throw new Error(t(problem));
    },
  };
}

export function tokenExpiryProblem(date: string | undefined, range: TokenExpiryRange) {
  if (!date) return "expiry.required";
  const instant = expiryDeadline(date).valueOf();
  if (!(instant > range.minimum && instant <= range.maximum)) return "expiry.invalid";
}

export default function TokenExpiryInput({ range, dateOnly, disabled, value = defaultTokenExpiry(range), onChange, id, ...aria }: AriaAttributes & {
  value?: TokenExpiry;
  onChange?: (value: TokenExpiry) => void;
  range: TokenExpiryRange;
  dateOnly?: boolean;
  disabled?: boolean;
  id?: string;
}) {
  const { t } = useTranslation("apikeys");
  const deadline = value.date ? expiryDeadline(value.date) : undefined;
  const previewId = id && deadline ? `${id}_deadline` : undefined;
  return (
    <div className="grid gap-2">
      {!dateOnly && <RadioGroup
        aria-label={t("expiry.label")}
        className="w-auto flex-row flex-wrap"
        value={value.mode}
        onValueChange={(mode) => {
          if (mode !== value.mode) onChange?.(mode === "date" ? defaultTokenExpiry(range) : { mode: "none" });
        }}
      >
        <RadioItem index={0} value="date" label={t("expiry.onDate")} />
        <RadioItem index={1} value="none" label={t("expiry.noExpiry")} />
      </RadioGroup>}
      {value.mode === "date" && (
        <div className="grid gap-1">
          <label htmlFor={id}>{t("expiry.date")}</label>
          <Input
            {...aria}
            id={id}
            disabled={disabled}
            type="date"
            aria-label={t("expiry.date")}
            aria-required="true"
            aria-describedby={[aria["aria-describedby"], previewId].filter(Boolean).join(" ") || undefined}
            min={dayjs(range.minimum).format("YYYY-MM-DD")}
            max={dayjs(range.maximum).subtract(1, "day").format("YYYY-MM-DD")}
            value={value.date ?? ""}
            onChange={(event) => onChange?.({ mode: "date", date: event.target.value })}
          />
          {deadline && <span id={previewId} className="text-label text-fg-muted">
            {t("expiry.deadline", { time: deadline.format("YYYY-MM-DD HH:mm [UTC]Z") })}
          </span>}
        </div>
      )}
    </div>
  );
}
