import { Card, Typography } from "antd";
import { useTranslation } from "react-i18next";
import PullProxies from "./PullProxies";
import PullSourceRules from "./PullSourceRules";
import Credentials from "./Credentials";
import SyncGroups from "./SyncGroups";
import { HelpTip } from "../../../ui-kit/HelpTip";
import { Tabs, TabsList, TabItem, TabPanel } from "../../../components/ui/tabs";
import { ConsoleIcon } from "../../../ui-kit/consoleIcons";

// Inactive tab labels match the settings tabs: darkened and slightly weighted.
const PULL_TAB_CLASS =
  "[&_[role=tab][aria-selected=false]_[data-label]>span]:font-medium [&_[role=tab][aria-selected=false]_[data-label]>span]:text-fg-default";

/**
 * PullSettingsCard is where an operator says how nodes get images and models:
 * source rules, the proxies nodes go out through, sync groups (shared by
 * images and models) and credentials. A
 * deployment carries no source of its own; every node reads these when it
 * pulls (ADR 0048).
 */
export default function PullSettingsCard() {
  const { t } = useTranslation("settings");
  return (
    <Card id="pull-settings" title={t("pull.title")}>
      <Typography.Paragraph type="secondary">{t("pull.description")} <HelpTip content={t("pull.descriptionHelp")} /></Typography.Paragraph>
      <Tabs defaultValue="rules" variant="segment">
        <TabsList>
          <TabItem value="rules" icon={ConsoleIcon.manifest} label={t("pull.tabs.rules")} className={PULL_TAB_CLASS} />
          <TabItem value="proxies" icon={ConsoleIcon.networks} label={t("pull.tabs.proxies")} className={PULL_TAB_CLASS} />
          <TabItem value="groups" icon={ConsoleIcon.batches} label={t("pull.tabs.groups")} className={PULL_TAB_CLASS} />
          <TabItem value="credentials" icon={ConsoleIcon.apiKeys} label={t("pull.tabs.credentials")} className={PULL_TAB_CLASS} />
        </TabsList>
        <TabPanel value="rules" className="pt-4"><PullSourceRules /></TabPanel>
        <TabPanel value="proxies" className="pt-4"><PullProxies /></TabPanel>
        <TabPanel value="groups" className="pt-4"><SyncGroups /></TabPanel>
        <TabPanel value="credentials" className="pt-4"><Credentials /></TabPanel>
      </Tabs>
    </Card>
  );
}
