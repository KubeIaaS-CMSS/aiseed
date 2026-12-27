import { useRef, useState } from "react";
import {
  Alert,
  Button,
  Card,
  Form,
  Input,
  Modal,
  Space,
  Switch,
  Tag,
  Tooltip,
  Typography,
  message,
} from "antd";
import { Link, useSearchParams } from "react-router-dom";
import { api, usePolling, useQueryPolling, type ApiKey, type ApiKeyExpiryPolicy, type ApiKeyScope } from "../api";
import { apiErrorText } from "../apiError";
import { analyticsApi, type KeyQualityList, type KeyUsageList, type UsageCounts } from "../analyticsApi";
import ResourceTable, { type ResourceColumn } from "../components/resourceTable/ResourceTable";
import PageHeader from "../components/PageHeader";
import { Button as ZButton } from "../components/ui/button";
import { Input as ZInput } from "../components/ui/input";
import { toast } from "../components/ui/toast";
import { Tooltip as ZTooltip } from "../components/ui/tooltip";
import { formatClock, formatTime } from "../i18n/datetime";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { ConfirmPopover } from "../ui-kit/ConfirmPopover";
import { useTranslation } from "react-i18next";
import { fmtCompact, fmtInt, fmtSeconds } from "./analytics/format";
import PlatformTokensCard from "./apikeys/PlatformTokensCard";
import TokenDeadline from "./apikeys/TokenDeadline";
import KeyRenewalModal from "./apikeys/KeyRenewalModal";
import { KeyConfigModal } from "./apikeys/KeyConfigModal";
import { ALL_DEPLOYMENTS, KeyScopeCell, KeyScopeInput, scopeRequest, scopeRule } from "./apikeys/KeyScope";
import SecretModal from "./apikeys/SecretModal";
import TokenExpiryInput, { defaultTokenExpiry, expiryTimestamp, tokenExpiryRange, tokenExpiryRule, type TokenExpiry } from "./apikeys/TokenExpiryInput";
import { KeyPriorityCell, usePriorityClasses } from "./apikeys/KeyPriority";
import { HelpTip } from "../ui-kit/HelpTip";
import { useTenantCanWrite } from "../components/tenantContext";

const { Paragraph, Text } = Typography;
const RefreshIcon = ConsoleIcon.refresh;
const ColumnsIcon = ConsoleIcon.settings;

const keyStatus = (key: ApiKey) => key.status ?? (key.revoked_at ? "revoked" : key.suspended_at ? "suspended" : "active");

export default function APIKeysPage() {
  const { t, i18n } = useTranslation("apikeys");
  const { t: tc } = useTranslation("common");
  const canWrite = useTenantCanWrite();
  const language = i18n.resolvedLanguage ?? "en";
  const [searchParams, setSearchParams] = useSearchParams();
  const expiry = searchParams.get("expiry") ?? "";
  const clearExpiry = () => { const next = new URLSearchParams(searchParams); next.delete("expiry"); setSearchParams(next); };
  const { data, refetch, loading, error, updatedAt } = useQueryPolling(() => api.apiKeys(expiry || undefined), 15000, expiry);
  const [createOpen, setCreateOpen] = useState(false);
  const [secret, setSecret] = useState<string | null>(null);
  const [showRevoked, setShowRevoked] = useState(false);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [editing, setEditing] = useState<ApiKey | null>(null);
  const [renewing, setRenewing] = useState<ApiKey | null>(null);
  const [suspensionBusy, setSuspensionBusy] = useState<string | null>(null);
  // Token usage is a convenience beside the keys: while it loads, or if it
  // fails, its columns read as a dash and the table is unaffected.
  const usage = usePolling<KeyUsageList>(() => analyticsApi.keyUsage(), 60000);
  // Key-level quality (requests, TTFT p95, errors) over the same 7 days.
  const quality = usePolling<KeyQualityList>(() => analyticsApi.keyQuality(), 60000);
  const priorityClasses = usePriorityClasses();
  const usageByPrefix = new Map((usage.data?.items ?? []).map((u) => [u.prefix, u]));
  const qualityByPrefix = new Map((quality.data?.items ?? []).map((q) => [q.prefix, q]));
  const keys = data?.items ?? [];
  const expiryPolicy = data?.expiry_policy;
  const revokedCount = keys.filter((k) => keyStatus(k) === "revoked").length;
  const shown = showRevoked ? keys : keys.filter((k) => keyStatus(k) !== "revoked");

  // tokensCell is a key's prompt + completion tokens over a period, linking to
  // that period's usage in Usage analytics; no record at all is a dash.
  const tokensCell = (k: ApiKey, counts: UsageCounts | undefined, range: "today" | "7d") => {
    if (!counts) return "—";
    const total = counts.prompt_tokens + counts.completion_tokens;
    const text = fmtCompact(total, language);
    if (counts.requests === 0) return text;
    return (
      <Tooltip title={t("tokens.tooltip", { input: fmtInt(counts.prompt_tokens), cached: fmtInt(counts.cached_tokens), output: fmtInt(counts.completion_tokens) })}>
        <Link to={`/analytics/usage?keyPrefix=${encodeURIComponent(k.prefix)}&range=${range}`} aria-label={t("tokens.open", { tokens: text, name: k.name })}>{text}</Link>
      </Tooltip>
    );
  };
  const tokensOf = (counts: UsageCounts | undefined) => (counts ? counts.prompt_tokens + counts.completion_tokens : null);
  const changeSuspension = async (key: ApiKey, suspended: boolean) => {
    if (suspensionBusy !== null) return;
    setSuspensionBusy(key.prefix);
    try {
      await api.setApiKeySuspension(key.prefix, suspended);
      message.success(t("suspension.success"));
      refetch();
    } catch (e) {
      message.error(t("suspension.failed", { detail: apiErrorText(tc, e) }));
    } finally {
      setSuspensionBusy(null);
    }
  };

  // A token has no detail of its own, so its name is plain text rather than a link.
  const columns: ResourceColumn<ApiKey>[] = [
    { key: "name", role: "name", align: "center", title: t("table.name"), width: 180, sortValue: (k) => k.name, render: (_: unknown, k: ApiKey) => <span className="inline-flex items-center gap-1">
      {k.name || "—"}
      {k.user_id === 0 && <HelpTip label={t("ownership.legacyLabel")} content={t("ownership.legacyHelp")} />}
    </span> },
    { key: "prefix", align: "center", title: t("table.prefix"), width: 150, render: (_: unknown, k: ApiKey) => <Text code>{k.prefix}</Text> },
    {
      key: "status",
      align: "center",
      title: t("table.status"),
      width: 120,
      sortValue: (k) => keyStatus(k),
      render: (_: unknown, k: ApiKey) => {
        const status = keyStatus(k);
        const tag = <Tag color={status === "active" ? "green" : status === "expired" ? "orange" : status === "suspended" ? "gold" : undefined}>{t(`status.${status}`)}</Tag>;
        return status === "revoked" && k.revoked_at
          ? <ZTooltip content={t("status.revokedAt", { time: formatTime(k.revoked_at) })}>{tag}</ZTooltip>
          : status === "suspended" && k.suspended_at
            ? <ZTooltip content={t("status.suspendedAt", { time: formatTime(k.suspended_at) })}>{tag}</ZTooltip>
          : tag;
      },
    },
    ...(expiryPolicy ? [{
      key: "expires_at",
      align: "center" as const,
      title: t("expiry.expiresAt"),
      width: 160,
      sortValue: (k: ApiKey) => k.expires_at,
      render: (_: unknown, k: ApiKey) => <TokenDeadline centered expiresAt={k.expires_at} seconds={k.remaining_seconds} />,
    }] : []),
    { key: "scope", align: "center", title: t("table.scope"), width: 200, render: (_: unknown, k: ApiKey) => <KeyScopeCell apiKey={k} /> },
    { key: "priority", align: "center", title: t("table.priority"), width: 180, render: (_: unknown, k: ApiKey) => <KeyPriorityCell apiKey={k} classes={priorityClasses} expirySupported={!!expiryPolicy} onChanged={refetch} /> },
    {
      key: "admission",
      align: "center",
      title: t("table.admission"),
      width: 130,
      sortValue: (k) => (k.max_concurrent ?? 0) + (k.max_rpm ?? 0),
      render: (_: unknown, k: ApiKey) => {
        const mc = k.max_concurrent ?? 0;
        const rpm = k.max_rpm ?? 0;
        const canEdit = k.actions?.edit_admission === true;
        const parts: string[] = [];
        if (mc > 0) parts.push(`${mc}c`);
        if (rpm > 0) parts.push(`${rpm}/m`);
        const text = parts.length > 0 ? parts.join(", ") : "—";
        if (!canEdit) return <span className={parts.length === 0 ? "text-fg-muted" : ""}>{text}</span>;
        return <ZButton variant="ghost" size="sm" className="text-fg-muted" aria-label={t("admission.editAria", { name: k.name })} onClick={() => setEditing(k)}>{text}</ZButton>;
      },
    },
    {
      key: "tokens_today",
      align: "center",
      title: t("table.tokensToday"),
      width: 110,
      defaultHidden: true,
      sortValue: (k) => tokensOf(usageByPrefix.get(k.prefix)?.today),
      render: (_: unknown, k: ApiKey) => tokensCell(k, usageByPrefix.get(k.prefix)?.today, "today"),
    },
    {
      key: "tokens_7d",
      align: "center",
      title: t("table.tokens7d"),
      width: 120,
      sortValue: (k) => tokensOf(usageByPrefix.get(k.prefix)?.last_7_days),
      render: (_: unknown, k: ApiKey) => tokensCell(k, usageByPrefix.get(k.prefix)?.last_7_days, "7d"),
    },
    {
      key: "requests_7d",
      align: "center",
      title: t("table.requests7d"),
      width: 100,
      sortValue: (k) => qualityByPrefix.get(k.prefix)?.requests,
      render: (_: unknown, k: ApiKey) => fmtInt(qualityByPrefix.get(k.prefix)?.requests),
    },
    {
      key: "ttft_p95",
      align: "center",
      title: t("table.ttftP95"),
      width: 100,
      defaultHidden: true,
      sortValue: (k) => qualityByPrefix.get(k.prefix)?.ttft_p95_ms,
      render: (_: unknown, k: ApiKey) => fmtSeconds(qualityByPrefix.get(k.prefix)?.ttft_p95_ms),
    },
    {
      key: "errors_7d",
      align: "center",
      title: t("table.errors7d"),
      width: 110,
      sortValue: (k) => qualityByPrefix.get(k.prefix)?.error,
      render: (_: unknown, k: ApiKey) => fmtInt(qualityByPrefix.get(k.prefix)?.error),
    },
    {
      key: "rejections_7d",
      align: "center",
      title: t("table.rejections7d"),
      width: 110,
      sortValue: (k) => qualityByPrefix.get(k.prefix)?.rejections,
      render: (_: unknown, k: ApiKey) => fmtInt(qualityByPrefix.get(k.prefix)?.rejections),
    },
    {
      key: "success_rate",
      align: "center",
      title: t("table.successRate"),
      width: 100,
      sortValue: (k) => {
        const q = qualityByPrefix.get(k.prefix);
        if (!q || q.requests === 0) return null;
        return (q.requests - q.error) / q.requests;
      },
      render: (_: unknown, k: ApiKey) => {
        const q = qualityByPrefix.get(k.prefix);
        if (!q || q.requests === 0) return "—";
        const rate = ((q.requests - q.error) / q.requests) * 100;
        return `${rate.toFixed(1)}%`;
      },
    },
    { key: "last_used", align: "center", title: t("table.lastUsed"), width: 160, sortValue: (k) => k.last_used, render: (_: unknown, k: ApiKey) => formatTime(k.last_used, t("never")) },
    { key: "created_at", align: "center", title: t("table.createdAt"), width: 160, defaultHidden: true, sortValue: (k) => k.created_at, render: (_: unknown, k: ApiKey) => formatTime(k.created_at) },
    {
      key: "action",
      role: "actions",
      width: 200,
      align: "center",
      render: (_: unknown, k: ApiKey) => {
        const canEditScope = canWrite && (expiryPolicy ? k.actions?.edit_scope : !k.revoked_at);
        const canRevoke = canWrite && (expiryPolicy ? k.actions?.revoke : !k.revoked_at);
        const canSuspend = canWrite && k.actions?.suspend === true;
        const canResume = canWrite && k.actions?.resume === true;
        const renewal = canWrite ? k.actions?.renew_expiry : undefined;
        const renewalLabel = t(renewal?.requires_confirmation ? "renew.restore" : "renew.extend");
        const suspensionBusyForRow = suspensionBusy === k.prefix;
        return (
          <div className="flex w-full items-center justify-between gap-1">
            <ZTooltip content={t("actions.details")}>
              <ZButton variant="ghost" size="sm" iconOnly asChild>
                <Link to={`/analytics/usage?keyPrefix=${encodeURIComponent(k.prefix)}&range=7d`} aria-label={t("actions.detailsAria", { name: k.name })}>
                  <ConsoleIcon.chart />
                </Link>
              </ZButton>
            </ZTooltip>
            {canWrite && (canEditScope || k.actions?.edit_admission) && <ZTooltip content={t("config.edit")}>
              <ZButton variant="ghost" size="sm" iconOnly aria-label={t("config.editAria", { name: k.name })} onClick={() => setEditing(k)}><ConsoleIcon.edit /></ZButton>
            </ZTooltip>}
            {renewal && <ZTooltip content={renewalLabel}>
              <ZButton variant="ghost" size="sm" iconOnly aria-label={renewalLabel} onClick={() => setRenewing(k)}><ConsoleIcon.scheduling /></ZButton>
            </ZTooltip>}
            {canSuspend && <ConfirmPopover
              title={t("suspension.suspendConfirm", { name: k.name })}
              confirmText={t("suspension.suspend")}
              cancelText={t("actions.cancel")}
              onConfirm={() => changeSuspension(k, true)}
              trigger={<ZButton variant="ghost" size="sm" iconOnly aria-label={t("suspension.suspend")} loading={suspensionBusyForRow}><ConsoleIcon.pause /></ZButton>}
            />}
            {canResume && <ConfirmPopover
              title={t("suspension.resumeConfirm", { name: k.name })}
              confirmText={t("suspension.resume")}
              cancelText={t("actions.cancel")}
              onConfirm={() => changeSuspension(k, false)}
              trigger={<ZButton variant="ghost" size="sm" iconOnly aria-label={t("suspension.resume")} loading={suspensionBusyForRow}><ConsoleIcon.play /></ZButton>}
            />}
            {canRevoke && <ConfirmPopover
              title={t("revoke.confirm", { name: k.name })}
              confirmText={t("actions.revoke")}
              cancelText={t("actions.cancel")}
              destructive
              onConfirm={async () => {
                try {
                  await api.revokeApiKey(k.prefix);
                  message.success(t("revoke.success"));
                  refetch();
                } catch (e) {
                  throw new Error(t("revoke.failed", { detail: (e as Error).message }));
                }
              }}
              trigger={<ZButton variant="ghost" size="sm" iconOnly className="text-fg-danger hover:text-fg-danger" aria-label={t("actions.revoke")} title={t("actions.revoke")}><ConsoleIcon.delete /></ZButton>}
            />}
          </div>
        );
      },
    },
  ];

  // Integration examples use the address this page was opened from.
  const gateway = window.location.origin;

  return (
    <>
      <PageHeader
        title={t("title")}
        description={t("description")}
      />
      {expiry && <ZButton onClick={clearExpiry}>{tc("resourceTable.clearFilters")}</ZButton>}
      <Card
        title={t("gateway.title")}
        style={{ marginBottom: 16 }}
        extra={
          <div className="flex flex-wrap items-center justify-end gap-2">
            <div className="flex flex-nowrap items-center gap-2">
              {updatedAt && <span className="resource-table-updated whitespace-nowrap text-label text-fg-muted" title={tc("dataTable.updatedAt", { time: formatTime(updatedAt) })}>{tc("dataTable.updatedAt", { time: formatClock(updatedAt) })}</span>}
              <ZButton iconOnly variant="tertiary" className="[&_svg]:size-4!" aria-label={tc("dataTable.refresh")} onClick={refetch}><RefreshIcon /></ZButton>
              <ZButton iconOnly variant="tertiary" className="[&_svg]:size-4!" aria-label={tc("resourceTable.settings")} onClick={() => setSettingsOpen(true)}><ColumnsIcon /></ZButton>
            </div>
            {canWrite && <Button type="primary" disabled={!data} onClick={() => setCreateOpen(true)}>{t("create.button")}</Button>}
          </div>
        }
      >
      <Paragraph type="secondary">{t("gateway.description")}</Paragraph>
      <ResourceTable<ApiKey>
        tableId="api-keys"
        rowKey="prefix"
        columns={columns}
        data={shown}
        loading={loading}
        error={error}
        onRefresh={refetch}
        updatedAt={updatedAt}
        toolsInHeader
        settingsOpen={settingsOpen}
        onSettingsOpenChange={setSettingsOpen}
        toolbar={revokedCount > 0 ? (
          <Space size={6}>
            <Switch size="small" checked={showRevoked} onChange={setShowRevoked} aria-label={t("showRevoked", { count: revokedCount })} />
            <Text type="secondary">{t("showRevoked", { count: revokedCount })}</Text>
          </Space>
        ) : undefined}
        emptyKind="data"
        emptyDescription={t("empty")}
      />

      <Alert
        style={{ marginTop: 16 }}
        type="info"
        message={t("usage")}
        description={
          <Paragraph style={{ margin: 0 }}>
            <pre className="code-block">
              {`curl ${gateway}/v1/chat/completions \\
  -H "Content-Type: application/json" \\
  -H "Authorization: Bearer <key>" \\
  -d '{"model":"<served_name>","messages":[{"role":"user","content":"hi"}]}'`}
            </pre>
            {t("usageBatches")} <Link to="/batches">{t("usageBatchesLink")}</Link>
          </Paragraph>
        }
      />

      <CreateModal
        open={createOpen}
        expiryPolicy={expiryPolicy}
        createAdmission={data?.create_admission}
        onClose={() => setCreateOpen(false)}
        onCreated={(key) => {
          setCreateOpen(false);
          setSecret(key);
          refetch();
        }}
      />
      <SecretModal secret={secret} onClose={() => setSecret(null)} />
      {renewing && <KeyRenewalModal apiKey={renewing} onClose={() => setRenewing(null)} onRefresh={refetch} />}
      {editing && <KeyConfigModal
        apiKey={editing}
        onClose={() => setEditing(null)}
        onSaved={() => {
          setEditing(null);
          refetch();
        }}
      />}
      </Card>
      <PlatformTokensCard expiry={expiry} />
    </>
  );
}

function CreateModal({
  open,
  expiryPolicy,
  createAdmission,
  onClose,
  onCreated,
}: {
  open: boolean;
  expiryPolicy?: ApiKeyExpiryPolicy;
  createAdmission?: boolean;
  onClose: () => void;
  onCreated: (key: string) => void;
}) {
  const { t } = useTranslation("apikeys");
  const { t: tc } = useTranslation("common");
  const [form] = Form.useForm<{ name: string; scope: ApiKeyScope; expiry?: TokenExpiry }>();
  const expiryRange = tokenExpiryRange(expiryPolicy);
  const [submitting, setSubmitting] = useState(false);
  const submittingRef = useRef(false);
  const [admConcurrent, setAdmConcurrent] = useState("");
  const [admRPM, setAdmRPM] = useState("");

  const submit = async () => {
    if (submittingRef.current) return;
    submittingRef.current = true;
    try {
      let v;
      try {
        v = await form.validateFields();
      } catch {
        // Form.Item presents validation errors beside the corresponding field.
        return;
      }
      // Ant Form preserves an unmounted field. Never drop a previously chosen
      // lifetime if a list refresh stops advertising expiry support.
      if (!expiryRange && form.getFieldValue("expiry")?.mode === "date") {
        message.error(t("expiry.unavailable"));
        return;
      }
      // Admission limits are optional; blank means no limit (0).
      const mc = admConcurrent.trim() === "" ? 0 : Number(admConcurrent);
      const rpm = admRPM.trim() === "" ? 0 : Number(admRPM);
      if (!Number.isInteger(mc) || !Number.isInteger(rpm) || mc < 0 || rpm < 0) {
        toast.error(t("admission.invalid"));
        return;
      }
      setSubmitting(true);
      const admission = mc > 0 || rpm > 0 ? { max_concurrent: mc, max_rpm: rpm } : undefined;
      const res = await api.createApiKey(v.name, scopeRequest(v.scope), expiryTimestamp(v.expiry), admission);
      form.resetFields();
      setAdmConcurrent("");
      setAdmRPM("");
      onCreated(res.key);
    } catch (e) {
      message.error(t("create.failed", { detail: apiErrorText(tc, e) }));
    } finally {
      submittingRef.current = false;
      setSubmitting(false);
    }
  };

  return (
    <Modal
      title={t("create.title")}
      open={open}
      onCancel={() => {
        form.resetFields();
        setAdmConcurrent("");
        setAdmRPM("");
        onClose();
      }}
      onOk={submit}
      confirmLoading={submitting}
      okText={t("actions.create")}
      cancelText={t("actions.cancel")}
      destroyOnHidden
    >
      <Form form={form} layout="vertical" clearOnDestroy>
        <Form.Item label={t("table.name")} name="name" rules={[{ required: true, whitespace: true, message: t("create.nameRequired") }]}>
          <Input placeholder={t("create.namePlaceholder")} onPressEnter={() => void submit()} />
        </Form.Item>
        <Form.Item label={t("scope.label")} name="scope" initialValue={ALL_DEPLOYMENTS} rules={[scopeRule(t)]}>
          <KeyScopeInput />
        </Form.Item>
        {createAdmission && (
          <div className="mb-6">
            <div className="mb-2 text-body text-fg-default">{t("table.admission")}</div>
            <div className="flex gap-3">
              <label className="flex min-w-0 flex-1 flex-col gap-1">
                <span className="text-caption text-fg-muted">{t("admission.maxConcurrent")}</span>
                <ZInput type="number" min={0} value={admConcurrent} onChange={(e) => setAdmConcurrent(e.target.value)} placeholder="0" />
              </label>
              <label className="flex min-w-0 flex-1 flex-col gap-1">
                <span className="text-caption text-fg-muted">{t("admission.maxRPM")}</span>
                <ZInput type="number" min={0} value={admRPM} onChange={(e) => setAdmRPM(e.target.value)} placeholder="0" />
              </label>
            </div>
            <p className="mt-1 text-caption text-fg-muted">{t("admission.hint")}</p>
          </div>
        )}
        {expiryRange && (
          <Form.Item
            label={t("expiry.label")}
            htmlFor=""
            name="expiry"
            initialValue={defaultTokenExpiry(expiryRange)}
            rules={[tokenExpiryRule(expiryRange, t)]}
          >
            <TokenExpiryInput range={expiryRange} />
          </Form.Item>
        )}
      </Form>
    </Modal>
  );
}
