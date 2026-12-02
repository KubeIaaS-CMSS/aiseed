import { Typography } from "antd";
import { useTranslation } from "react-i18next";
import { formatTimeSec } from "../../i18n/datetime";
import { colors } from "../../theme/tokens";

// Shared "data as of ..." caption for both monitor pages. as_of <= 0 means
// the server has no sample at all yet (a brand new deployment, or a fixture
// with no data) - formatting it as a time would print the 1970 epoch, so
// that state gets its own sentence instead. `stale` gets its own visible
// sentence too (not just a color change), so its meaning survives grayscale
// screenshots, colorblind users and plain-text assertions alike.
//
// metricsSource is the ADR 0085 read-source badge: "vm" says these series
// came from the VictoriaMetrics mirror, "shadow" says the embedded store
// answered while the mirror soaks in the background. "sqlite" is the
// default and stays silent - a badge that always shows says nothing.
export default function AsOfCaption({ asOf, stale, metricsSource = "sqlite" }: { asOf: number; stale: boolean; metricsSource?: "sqlite" | "vm" | "shadow" }) {
  const { t } = useTranslation("monitoring");
  return (
    <Typography.Text style={{ display: "block", marginBottom: 8, fontSize: 12, color: stale ? colors.warningText : colors.muted }}>
      {asOf > 0 ? t("overview.asOf", { time: formatTimeSec(asOf) }) : t("overview.noSamples")}
      {stale && ` ${t("overview.stale")}`}
      {metricsSource !== "sqlite" && ` ${t(`overview.source.${metricsSource}`)}`}
    </Typography.Text>
  );
}
