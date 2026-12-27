import { useTranslation } from "react-i18next";
import { Button } from "./ui/button";
import { toast } from "./ui/toast";
import { DropdownContent, DropdownMenu, DropdownTrigger } from "./ui/dropdown";
import { MenuItem } from "./ui/menu-item";
import { useTenantContext } from "./tenantContext";

export default function TenantSwitcher() {
  const { t } = useTranslation("tenant");
  const { memberships, activeTenantID, loading, switching, switchTenant } = useTenantContext();
  if (loading || memberships.length < 2) return null;
  const activeIndex = memberships.findIndex((item) => item.tenant_id === activeTenantID);
  const active = memberships[activeIndex];
  const choose = (tenantID: number) => {
    if (switching || tenantID === activeTenantID) return;
    void switchTenant(tenantID).catch(() => toast.error(t("switchFailed")));
  };
  return (
    <DropdownMenu>
      <DropdownTrigger render={<Button variant="secondary" size="md" aria-label={t("switch")} disabled={switching}>{active?.name ?? t("switch")}</Button>} />
      <DropdownContent align="end" checkedIndex={activeIndex < 0 ? undefined : activeIndex}>
        {memberships.map((membership, index) => (
          <MenuItem key={membership.tenant_id} index={index} label={`${membership.name} (${membership.role})`} checked={index === activeIndex} onSelect={() => choose(membership.tenant_id)} />
        ))}
      </DropdownContent>
    </DropdownMenu>
  );
}
