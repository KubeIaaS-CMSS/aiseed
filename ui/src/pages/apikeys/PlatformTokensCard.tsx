import { useRef, useState } from "react";
import { Alert, Button, Card, Form, Input, Modal, Radio, Tag, Typography, message } from "antd";
import { useTranslation } from "react-i18next";
import { api, useQueryPolling, type PlatformToken } from "../../api";
import { apiErrorText } from "../../apiError";
import { Button as ZButton } from "../../components/ui/button";
import ResourceTable, { type ResourceColumn } from "../../components/resourceTable/ResourceTable";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { formatClock, formatTime } from "../../i18n/datetime";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import SecretModal from "./SecretModal";
import TokenDeadline from "./TokenDeadline";
import TokenExpiryInput, { defaultTokenExpiry, expiryTimestamp, tokenExpiryRange, tokenExpiryRule, type TokenExpiry, type TokenExpiryRange } from "./TokenExpiryInput";
import PlatformTokenRenewalModal from "./PlatformTokenRenewalModal";

const { Paragraph, Text } = Typography;
const RefreshIcon = ConsoleIcon.refresh;
const ColumnsIcon = ConsoleIcon.settings;

/**
 * PlatformTokensCard manages the signed-in user's platform API tokens: the
 * credential for the management API and MCP, as opposed to the gateway keys
 * that call deployed models.
 */
export default function PlatformTokensCard({ expiry = "" }: { expiry?: string }) {
  const { t } = useTranslation("apikeys");
  const { t: tCommon } = useTranslation("common");
  const { data, refetch, loading, error, updatedAt } = useQueryPolling(() => api.platformTokens(expiry || undefined), 15000, expiry);
  const expiryRange = tokenExpiryRange(data?.expiry_policy);
  const [createOpen, setCreateOpen] = useState(false);
  const [secret, setSecret] = useState<string | null>(null);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [renewing, setRenewing] = useState<PlatformToken | null>(null);

  const columns: ResourceColumn<PlatformToken>[] = [
    { key: "name", role: "name", align: "center", title: t("table.name"), width: 200, sortValue: (k) => k.name, render: (_: unknown, k: PlatformToken) => <Text strong>{k.name}</Text> },
    { key: "prefix", align: "center", title: t("table.prefix"), width: 150, render: (_: unknown, k: PlatformToken) => <Text code>{k.prefix}</Text> },
    {
      key: "scope",
      align: "center",
      title: t("platform.scope"), width: 110, sortValue: (k) => k.scope,
      render: (_: unknown, k: PlatformToken) => <Tag color={k.scope === "write" ? "orange" : "blue"}>{t(`platform.scopes.${k.scope}`)}</Tag>,
    },
    { key: "last_used_at", align: "center", title: t("table.lastUsed"), width: 170, sortValue: (k) => k.last_used_at ?? "", render: (_: unknown, k: PlatformToken) => formatTime(k.last_used_at ?? undefined, t("never")) },
    { key: "expires_at", align: "center", title: t("platform.expiresAt"), width: 180, sortValue: (k) => k.expires_at ?? "", render: (_: unknown, k: PlatformToken) => (
      <TokenDeadline centered expiresAt={k.expires_at} seconds={k.remaining_seconds} inactive={k.expired ? "expired" : undefined} />
    ) },
    { key: "created_at", align: "center", title: t("table.createdAt"), width: 170, sortValue: (k) => k.created_at, render: (_: unknown, k: PlatformToken) => formatTime(k.created_at) },
    {
      key: "action",
      role: "actions",
      width: 120,
      align: "center",
      render: (_: unknown, k: PlatformToken) => <div className="flex items-center justify-center gap-1">
        {k.renew_expiry && <ZButton variant="ghost" size="sm" iconOnly aria-label={t(k.renew_expiry.requires_confirmation ? "renew.restore" : "renew.extend")} title={t(k.renew_expiry.requires_confirmation ? "renew.restore" : "renew.extend")} onClick={() => setRenewing(k)}><ConsoleIcon.scheduling /></ZButton>}
        <ConfirmPopover
          title={t("platform.revokeConfirm", { name: k.name })}
          confirmText={t("platform.revoke")}
          cancelText={t("actions.cancel")}
          destructive
          onConfirm={async () => {
            try {
              await api.deletePlatformToken(k.id);
              message.success(t("platform.revoked"));
              refetch();
            } catch (e) {
              throw new Error(apiErrorText(tCommon, e));
            }
          }}
          trigger={<ZButton variant="ghost" size="sm" iconOnly className="text-fg-danger hover:text-fg-danger" aria-label={t("platform.revoke")} title={t("platform.revoke")}><ConsoleIcon.delete /></ZButton>}
        />
      </div>,
    },
  ];

  return (
    <Card
      title={t("platform.title")}
      extra={
        <div className="flex flex-wrap items-center justify-end gap-2">
          <div className="flex flex-nowrap items-center gap-2">
            {updatedAt && <span className="resource-table-updated whitespace-nowrap text-label text-fg-muted" title={tCommon("dataTable.updatedAt", { time: formatTime(updatedAt) })}>{tCommon("dataTable.updatedAt", { time: formatClock(updatedAt) })}</span>}
            <ZButton iconOnly variant="tertiary" className="[&_svg]:size-4!" aria-label={tCommon("dataTable.refresh")} onClick={refetch}><RefreshIcon /></ZButton>
            <ZButton iconOnly variant="tertiary" className="[&_svg]:size-4!" aria-label={tCommon("resourceTable.settings")} onClick={() => setSettingsOpen(true)}><ColumnsIcon /></ZButton>
          </div>
          <Button type="primary" disabled={!expiryRange} onClick={() => setCreateOpen(true)}>{t("platform.create")}</Button>
        </div>
      }
    >
      <Paragraph type="secondary">{t("platform.description")}</Paragraph>
      <ResourceTable<PlatformToken>
        tableId="platform-tokens"
        rowKey="id"
        columns={columns}
        data={data?.items ?? []}
        loading={loading}
        error={error}
        onRefresh={refetch}
        updatedAt={updatedAt}
        toolsInHeader
        settingsOpen={settingsOpen}
        onSettingsOpenChange={setSettingsOpen}
        emptyKind="data"
        emptyDescription={t("platform.empty")}
      />
      <Alert
        style={{ marginTop: 16 }}
        type="info"
        message={t("usage")}
        description={
          <pre className="code-block">
            {`curl ${window.location.origin}/api/v1/nodes \\
  -H "Authorization: Bearer <gwp_token>"`}
          </pre>
        }
      />
      <CreateModal
        open={createOpen}
 scopes={data?.scopes ?? []}
        expiryRange={expiryRange}
        onClose={() => setCreateOpen(false)}
        onCreated={(token) => {
          setCreateOpen(false);
          setSecret(token);
          refetch();
        }}
      />
      <SecretModal secret={secret} onClose={() => setSecret(null)} />
      {renewing && <PlatformTokenRenewalModal token={renewing} onClose={() => setRenewing(null)} onRefresh={refetch} />}
    </Card>
  );
}

function CreateModal({ open, scopes, expiryRange, onClose, onCreated }: {
  open: boolean;
 scopes: PlatformToken["scope"][];
  expiryRange?: TokenExpiryRange;
  onClose: () => void;
  onCreated: (token: string) => void;
}) {
  const { t } = useTranslation("apikeys");
  const { t: tCommon } = useTranslation("common");
  const [form] = Form.useForm<{ name: string; scope: PlatformToken["scope"]; expiry: TokenExpiry }>();
  const [submitting, setSubmitting] = useState(false);
  const submittingRef = useRef(false);

  const submit = async () => {
    if (submittingRef.current) return;
    submittingRef.current = true;
    try {
      if (!expiryRange) {
        message.error(t("expiry.unavailable"));
        return;
      }
      let v;
      try {
        v = await form.validateFields();
      } catch {
        // Form.Item already associates validation errors with their fields.
        return;
      }
      setSubmitting(true);
      const res = await api.createPlatformToken({ name: v.name.trim(), scope: v.scope, expires_at: expiryTimestamp(v.expiry) });
      form.resetFields();
      onCreated(res.token);
    } catch (e) {
      message.error(apiErrorText(tCommon, e));
    } finally {
      submittingRef.current = false;
      setSubmitting(false);
    }
  };

  return (
    <Modal title={t("platform.createTitle")} open={open} onCancel={onClose} onOk={submit} confirmLoading={submitting} okText={t("actions.create")} cancelText={t("actions.cancel")} destroyOnHidden>
      <Form form={form} layout="vertical" clearOnDestroy initialValues={{ scope: "read" }}>
        <Form.Item label={t("table.name")} name="name" rules={[
          { required: true, whitespace: true, message: t("create.nameRequired") },
          { validator: (_, value: string | undefined) => new TextEncoder().encode(value?.trim() ?? "").length <= 128
            ? Promise.resolve()
            : Promise.reject(new Error(t("platform.nameTooLong"))) },
        ]}>
          <Input placeholder={t("platform.namePlaceholder")} onPressEnter={() => void submit()} />
        </Form.Item>
        <Form.Item label={t("platform.scope")} name="scope" extra={t("platform.scopeHelp")}>
          <Radio.Group
            options={scopes.map((value) => ({value, label: t(`platform.scopes.${value}`)}))}
          />
        </Form.Item>
        {expiryRange && (
          <Form.Item label={t("expiry.label")} htmlFor="" name="expiry"
            initialValue={defaultTokenExpiry(expiryRange)} rules={[tokenExpiryRule(expiryRange, t)]}
          >
            <TokenExpiryInput range={expiryRange} />
          </Form.Item>
        )}
      </Form>
    </Modal>
  );
}
