import { useState } from "react";
import {
  Alert,
  Button,
  Card,
  Space,
  Typography,
  Upload,
} from "antd";
import { PlusOutlined, ReloadOutlined, UploadOutlined } from "@ant-design/icons";
import { useTranslation } from "react-i18next";
import type { ImageSeries } from "../../api";
import PageHeader from "../../components/PageHeader";
import { useTenantCanWrite } from "../../components/tenantContext";
import { Tabs, TabsList, TabItem } from "../../components/ui/tabs";
import { Button as ZButton } from "../../components/ui/button";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import type { IconComponent } from "../../lib/icon-context";
import { formatClock, formatTime } from "../../i18n/datetime";
import ImageSeriesTable from "./ImageSeriesTable";
import ImageSummaryCards from "./ImageSummaryCards";

const { Text } = Typography;
const RefreshIcon = ConsoleIcon.refresh;
const ColumnsIcon = ConsoleIcon.settings;

export type ImageSourceTab = "official" | "community" | "custom";
const IMAGE_SOURCE_TABS: readonly ImageSourceTab[] = ["official", "community", "custom"];
const IMAGE_SOURCE_ICONS: Record<ImageSourceTab, IconComponent> = {
  official: ConsoleIcon.images,
  community: ConsoleIcon.platforms,
  custom: ConsoleIcon.imageAdd,
};
// Inactive tab labels are darkened and slightly weighted so the three sources
// stay legible at a glance.
const IMAGE_TAB_CLASS =
  "[&_[role=tab][aria-selected=false]_[data-label]>span]:font-medium [&_[role=tab][aria-selected=false]_[data-label]>span]:text-fg-default";


type Props = {
  sourceTab: ImageSourceTab;
  onSourceTabChange: (tab: ImageSourceTab) => void;
  series: ImageSeries[];
  loading: boolean;
  error?: Error | null;
  updatedAt?: Date | null;
  /** The catalog version the last check or upload in this session brought in. */
  catalogVersion: string;
  syncingCatalog: boolean;
  onSyncCatalog: () => void;
  uploadingManifest: boolean;
  onUploadManifest: (file: File) => void;
  onOpenImport: () => void;
  totalVersions: number;
  distributed: number;
  catalogBytes?: number;
  localBytes?: number;
  catalogUnknown: number;
  localUnknown: number;
  sourceError: string | null;
  onDismissSourceError: () => void;
  onRefresh: () => void;
  onOpenSeries: (row: ImageSeries) => void;
  onToggleSeries: (row: ImageSeries, enabled: boolean) => void;
  onDeleteSeries: (row: ImageSeries) => void;
};

export default function ImagesPageOverview({
  sourceTab,
  onSourceTabChange,
  series,
  loading,
  error,
  updatedAt,
  catalogVersion,
  syncingCatalog,
  onSyncCatalog,
  uploadingManifest,
  onUploadManifest,
  onOpenImport,
  totalVersions,
  distributed,
  catalogBytes,
  localBytes,
  catalogUnknown,
  localUnknown,
  sourceError,
  onDismissSourceError,
  onRefresh,
  onOpenSeries,
  onToggleSeries,
  onDeleteSeries,
}: Props) {
  const { t } = useTranslation("images");
  const { t: tc } = useTranslation("common");
  const canWrite = useTenantCanWrite();
  const [seriesSettingsOpen, setSeriesSettingsOpen] = useState(false);
  return (
    <>
      <PageHeader
        title={t("page.title")}
        description={t("page.description")}
        extra={
          <Button icon={<ReloadOutlined />} loading={loading} onClick={onRefresh}>
            {t("page.refresh")}
          </Button>
        }
      />
      <Tabs className="mb-4" value={sourceTab} onValueChange={(key) => onSourceTabChange(key as ImageSourceTab)} variant="segment">
        <TabsList>
          {IMAGE_SOURCE_TABS.map((key) => (
            <TabItem key={key} value={key} icon={IMAGE_SOURCE_ICONS[key]} label={t(`page.tab.${key}`)} className={IMAGE_TAB_CLASS} />
          ))}
        </TabsList>
      </Tabs>
      {sourceTab === "official" && (
        <Card size="small" style={{ marginBottom: 16 }}>
          <Space wrap>
            {canWrite && <>
              <Button type="primary" loading={syncingCatalog} disabled={uploadingManifest} onClick={onSyncCatalog}>
                {t("page.catalog.update")}
              </Button>
              <Upload
                accept=".json,application/json"
                showUploadList={false}
                disabled={syncingCatalog || uploadingManifest}
                beforeUpload={(file) => {
                  onUploadManifest(file);
                  return false;
                }}
              >
                <Button icon={<UploadOutlined />} loading={uploadingManifest} disabled={syncingCatalog}>
                  {t("page.catalog.upload")}
                </Button>
              </Upload>
            </>}
            <Text type="secondary">
              {catalogVersion ? t("page.catalog.version", { version: catalogVersion }) : t("page.catalog.hint")}
            </Text>
          </Space>
        </Card>
      )}
      {canWrite && sourceTab !== "official" && (
        <Space style={{ marginBottom: 12 }}>
          <Button icon={<PlusOutlined />} type="primary" onClick={onOpenImport}>
            {t(sourceTab === "community" ? "page.addCommunity" : "page.addCustom")}
          </Button>
        </Space>
      )}
      <ImageSummaryCards
        seriesCount={series.length}
        totalVersions={totalVersions}
        distributed={distributed}
        catalogBytes={catalogBytes}
        localBytes={localBytes}
        catalogUnknown={catalogUnknown}
        localUnknown={localUnknown}
      />
      {sourceError && (
        <Alert
          type="warning"
          showIcon
          closable
          onClose={onDismissSourceError}
          message={t("page.operationNotice")}
          description={sourceError}
        />
      )}
      {error && (
        <Alert
          type="error"
          showIcon
          message={t("page.loadFailed")}
          description={error.message}
          action={<Button onClick={onRefresh}>{t("common.retry")}</Button>}
        />
      )}
      <Card
        title={t("page.seriesTitle")}
        extra={
          <div className="flex flex-nowrap items-center gap-2">
            {updatedAt && <span className="resource-table-updated whitespace-nowrap text-label text-fg-muted" title={tc("dataTable.updatedAt", { time: formatTime(updatedAt) })}>{tc("dataTable.updatedAt", { time: formatClock(updatedAt) })}</span>}
            {onRefresh && <ZButton iconOnly variant="tertiary" className="[&_svg]:size-4!" aria-label={tc("dataTable.refresh")} onClick={onRefresh}><RefreshIcon /></ZButton>}
            <ZButton iconOnly variant="tertiary" className="[&_svg]:size-4!" aria-label={tc("resourceTable.settings")} onClick={() => setSeriesSettingsOpen(true)}><ColumnsIcon /></ZButton>
          </div>
        }
      >
        <ImageSeriesTable
          rows={series}
          loading={loading}
          updatedAt={updatedAt}
          onRefresh={onRefresh}
          settingsOpen={seriesSettingsOpen}
          onSettingsOpenChange={setSeriesSettingsOpen}
          onOpen={onOpenSeries}
          onToggle={onToggleSeries}
          onDelete={onDeleteSeries}
        />
      </Card>
    </>
  );
}
