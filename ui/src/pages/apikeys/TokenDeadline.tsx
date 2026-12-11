import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { formatTime } from "../../i18n/datetime";

export function remainingTokenTime(t: TFunction<"apikeys">, seconds: number): string {
  const minutes = Math.floor(seconds / 60);
  const hours = Math.floor(minutes / 60);
  const days = Math.floor(hours / 24);
  if (days) return t("remaining.daysHours", { days, hours: hours % 24 });
  if (hours) return t("remaining.hoursMinutes", { hours, minutes: minutes % 60 });
  if (minutes) return t("remaining.minutes", { minutes });
  return t("remaining.lessThanMinute");
}

export default function TokenDeadline({ expiresAt, seconds, inactive, centered }: {
  expiresAt?: string | null;
  seconds?: number;
  inactive?: "expired" | "revoked";
  /** A column that centers its cells cannot move this block: a flex column
   *  fills the cell width, so text-align never reaches its lines. */
  centered?: boolean;
}) {
  const { t } = useTranslation("apikeys");
  if (!expiresAt) return inactive ? t(`status.${inactive}`) : t("expiry.noExpiry");
  return (
    <span className={centered ? "flex flex-col items-center" : "flex flex-col"}>
      <span>{formatTime(expiresAt)}</span>
      {seconds !== undefined && <span className="text-label text-fg-muted">{remainingTokenTime(t, seconds)}</span>}
      {inactive && <span className="text-label text-fg-muted">{t(`status.${inactive}`)}</span>}
    </span>
  );
}
