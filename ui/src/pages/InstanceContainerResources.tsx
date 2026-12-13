import { useTranslation } from "react-i18next";
import type { Instance } from "../api";
import type { ContainerResources } from "../containerResources";
import DeploymentInfoField, { DeploymentInfoList } from "./DeploymentInfoField";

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
