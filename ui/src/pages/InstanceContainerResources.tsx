import { useTranslation } from "react-i18next";
import { api, useQueryPolling, type Instance } from "../api";
import { Button } from "../components/ui/button";
import type { ContainerResources } from "../containerResources";
import DeploymentInfoField, { DeploymentInfoList } from "./DeploymentInfoField";

// Deployment rows carry the startup snapshot. Only the selected instance's
// detail supplies the server's next-start projection; never resolve it here
// or read every instance in the fleet to populate one panel.
export function LiveInstanceContainerResources({ inst }: { inst: Instance }) {
  const { t } = useTranslation("deploy");
  const detail = useQueryPolling(() => api.instance(inst.uuid), 5000, inst.uuid);
  const fresh = !detail.error && detail.data?.uuid === inst.uuid ? detail.data : inst;
  return <>
    <InstanceContainerResources inst={fresh} />
    {detail.loading && <span role="status">{t("containerResources.loading")}</span>}
    {detail.error && <div role="alert">
      {t("containerResources.loadFailed")}{" "}
      <Button variant="tertiary" size="xs" onClick={() => void detail.refetch()}>{t("containerResources.retry")}</Button>
    </div>}
  </>;
}

export default function InstanceContainerResources({ inst }: { inst: Instance }) {
  const { t } = useTranslation("deploy");
  const text = (resources?: ContainerResources) => resources
    ? t("containerResources.values", {
      cpu: resources.cpu_millis > 0 ? t("containerResources.cores", { count: resources.cpu_millis / 1000 }) : t("containerResources.unlimited"),
      memory: resources.memory_bytes > 0 ? `${+(resources.memory_bytes / 2 ** 30).toFixed(2)} GiB` : t("containerResources.unlimited"),
    }) : t("containerResources.unlimited");
  return <DeploymentInfoList>
    <DeploymentInfoField label={t(inst.resources?.memory_source === "legacy_docker_args" || inst.resources?.cpu_source === "legacy_docker_args" ? "containerResources.legacy" : "containerResources.actual")}>{text(inst.resources)}</DeploymentInfoField>
    {(inst.next_resources || inst.next_unlimited) && <DeploymentInfoField label={t("containerResources.next")}>{text(inst.next_resources)}</DeploymentInfoField>}
  </DeploymentInfoList>;
}
