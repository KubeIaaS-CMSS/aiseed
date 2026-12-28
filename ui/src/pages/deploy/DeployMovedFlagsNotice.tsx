import { useState } from "react";
import { Alert, Button } from "antd";
import { useTranslation } from "react-i18next";
import type { MovedLaunchFlag } from "../../api";

export default function DeployMovedFlagsNotice({
  moved,
}: {
  moved?: MovedLaunchFlag[];
}) {
  const { t } = useTranslation("deploy");
  const signature = JSON.stringify(moved ?? []);
  const [dismissedSignature, setDismissedSignature] = useState("");
  if (!moved?.length || dismissedSignature === signature) return null;
  return (
    <Alert
      className="deploy-moved-flags"
      type="info"
      showIcon
      message={t("launchConfig.moved", {
        keys: moved.map((item) => item.key).join(", "),
      })}
      action={
        <Button
          size="small"
          type="text"
          onClick={() => setDismissedSignature(signature)}
        >
          {t("launchConfig.movedDismiss")}
        </Button>
      }
    />
  );
}
