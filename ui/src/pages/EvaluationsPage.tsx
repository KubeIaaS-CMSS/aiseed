import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { CopyOutlined, DeleteOutlined, DiffOutlined, PlusOutlined } from "@ant-design/icons";
import { Button, Popconfirm, Space, Tag, Tooltip, message } from "antd";
import { Button as ZButton } from "../components/ui/button";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import ResourceTable, { type ResourceColumn } from "../components/resourceTable/ResourceTable";
import { useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { api, useEvents, usePolling, type BenchmarkRun, type List } from "../api";
import { Tooltip as HintTooltip } from "../components/ui/tooltip";
import PageHeader from "../components/PageHeader";
import { useTenantCanWrite } from "../components/tenantContext";
import BenchmarkWizard, { type WizardPreset } from "./evaluations/BenchmarkWizard";
import { bestPoint, deletedTargetLabelKeys, format, queueBlockersText, targetLabel } from "./evaluations/evaluationUtils";
import { createRefreshCoalescer } from "./evaluations/evaluationRefresh";
import { formatClock, formatTime } from "../i18n/datetime";
import { localizedText } from "../i18n/localizedText";
import { useWizardTargets } from "./evaluations/useWizardTargets";

export default function EvaluationsPage() {
	const { t, i18n } = useTranslation("evaluations");
	const { t: tc } = useTranslation("common");
	const canWrite = useTenantCanWrite();
	const language = i18n.resolvedLanguage || i18n.language;
	const navigate = useNavigate();
	const [params, setParams] = useSearchParams();
	const runsQuery = usePolling<List<BenchmarkRun>>(api.benchmarks, 3000);
	const metaQuery = usePolling(api.benchmarkMeta, 60000);
	const refreshRef = useRef(runsQuery.refresh);
	refreshRef.current = runsQuery.refresh;
	const refreshCoalescer = useMemo(() => createRefreshCoalescer(() => refreshRef.current(), 1000), []);
	useEffect(() => () => refreshCoalescer.dispose(), [refreshCoalescer]);
	useEvents("benchmark", refreshCoalescer.trigger);
	useEvents("deployment", refreshCoalescer.trigger);
	const [selected, setSelected] = useState<number[]>([]);
	const [settingsOpen, setSettingsOpen] = useState(false);
	const [localPreset, setLocalPreset] = useState<WizardPreset>();
	const open = params.has("create") || !!localPreset;
	const runs = runsQuery.data?.items ?? [];
	const queryPreset: WizardPreset | undefined = params.has("create") ? {
		mode: (["grid", "saturation", "sla"].includes(params.get("create") || "") ? params.get("create") : undefined) as BenchmarkRun["mode"] | undefined,
		deploymentID: Number(params.get("deployment_id")) || undefined,
	} : undefined;
	const preset = localPreset || queryPreset;
	const targets = useWizardTargets(open);
	const meta = metaQuery.data;
	const initialLoading = (runsQuery.loading && !runsQuery.data) || (metaQuery.loading && !metaQuery.data);

	const closeWizard = () => {
		setLocalPreset(undefined);
		if (params.has("create")) {
			const next = new URLSearchParams(params);
			next.delete("create"); next.delete("deployment_id");
			setParams(next, { replace: true });
		}
	};
	const compare = () => {
		if (selected.length < 2 || selected.length > 5) return;
		const search = new URLSearchParams();
		search.set("ids", selected.join(","));
		navigate(`/evaluations/compare?${search}`);
	};

	const modeLabel = (mode: string) => localizedText(meta?.modes.find((item) => item.value === mode)?.label, language) || mode;
	const kindLabel = (kind: string) => localizedText(meta?.conflict_kinds?.find((item) => item.value === kind)?.label, language) || kind;
	const statusLabel = (state: string) => localizedText(meta?.statuses.find((status) => status.value === state)?.label, language) || state;
	const columns: ResourceColumn<BenchmarkRun>[] = [
		{ key: "name", role: "name", title: t("list.column.name"), width: 280, sortValue: (run) => run.name || `Run #${run.id}`, render: (_, run) => <Button type="link" onClick={() => navigate(`/evaluations/${run.id}`)}>{run.name || `Run #${run.id}`}</Button> },
		{ key: "target", title: t("list.column.target"), width: 220, sortValue: (run) => targetLabel(run, run.target_snapshot?.deployment_name, t), render: (_, run) => <Space size={6}>{targetLabel(run, run.target_snapshot?.deployment_name, t)}{deletedTargetLabelKeys(run).map((key) => <Tag key={key}>{t(key)}</Tag>)}</Space> },
		{ key: "mode", title: t("list.column.mode"), width: 150, sortValue: (run) => modeLabel(run.mode), filters: (meta?.modes ?? []).map((mode) => ({ value: mode.value, text: localizedText(mode.label, language) })), onFilter: (value, run) => run.mode === value, render: (_, run) => modeLabel(run.mode) },
		{ key: "state", title: t("list.column.status"), width: 200, sortValue: (run) => statusLabel(run.state), filters: (meta?.statuses ?? []).map((status) => ({ value: status.value, text: localizedText(status.label, language) })), onFilter: (value, run) => run.state === value, render: (_, run) => { const item = meta?.statuses.find((status) => status.value === run.state); const tag = <Tag color={item?.color || "default"}>{statusLabel(run.state)}</Tag>; return run.queue ? <QueueStatus run={run} tag={tag} kindLabel={kindLabel} /> : tag; } },
		{ key: "verdict", title: t("list.column.verdict"), width: 260, render: (_, run) => verdictSummary(run, t) },
		{ key: "created_at", title: t("list.column.time"), width: 180, sortValue: (run) => run.created_at, render: (_, run) => <span className="tabular-nums">{formatTime(run.created_at)}</span> },
		{ key: "actions", role: "actions", title: t("list.column.actions"), width: 120, render: (_, run) => <Space size={2}>
			<Tooltip title={t("list.rerun")}><Button type="text" size="small" icon={<CopyOutlined />} aria-label={t("list.rerun")} onClick={() => setLocalPreset({ sourceRun: run.deployment_deleted || run.instance_deleted ? { ...run, deployment_id: undefined, instance_uuid: undefined } : run })} /></Tooltip>
			<Popconfirm title={t("list.deleteTitle")} description={run.can_delete ? t("list.deleteDescription") : t("list.deleteRunning")} disabled={!run.can_delete} onConfirm={async () => { try { await api.deleteBenchmark(run.id); setSelected((ids) => ids.filter((id) => id !== run.id)); await runsQuery.refetch(); message.success(t("list.deleted")); } catch (error) { message.error((error as Error).message); } }}>
				<Tooltip title={t("list.delete")}><Button danger type="text" size="small" disabled={!run.can_delete} icon={<DeleteOutlined />} aria-label={t("list.delete")} /></Tooltip>
			</Popconfirm>
		</Space> },
	];

	// The list lives in a bordered panel like the other list pages; its header
	// carries the refresh / updated / settings tools so the table toolbar stays
	// reserved for filters. The empty state fills that panel with one flat
	// column per question: no second set of card frames and no narrow island
	// floating in the middle of a wide table.
	const emptyAction = meta?.modes.length ? <div className="grid w-full grid-cols-1 divide-y divide-border-subtle rounded-lg md:grid-cols-3 md:divide-x md:divide-y-0">{meta.modes.map((mode) => <button
		type="button"
		key={mode.value}
		className="flex min-h-20 flex-col justify-center gap-1 px-4 py-4 text-center transition-colors hover:bg-hover focus-visible:ring-1 focus-visible:ring-focus-ring"
		onClick={() => setLocalPreset({ mode: mode.value as BenchmarkRun["mode"] })}
	>
		<span className="text-body font-semibold text-fg-default">{localizedText(mode.label, language)}</span>
		<span className="text-label text-fg-muted">{localizedText(mode.description, language)}</span>
	</button>)}</div> : undefined;
	return <div>
		<PageHeader title={t("list.title")} description={t("list.description")} extra={<Space><Button icon={<DiffOutlined />} disabled={selected.length < 2 || selected.length > 5} onClick={compare}>{t("list.compare", { count: selected.length })}</Button>{canWrite && <Button type="primary" icon={<PlusOutlined />} onClick={() => setLocalPreset({})}>{t("list.new")}</Button>}</Space>} />
		<div className="rounded-xl border border-border-subtle bg-surface-floating p-4">
			<div className="mb-3 flex flex-wrap items-center justify-between gap-2">
				<h2 className="text-body font-semibold text-fg-default">{t("list.listTitle")}</h2>
				<div className="flex flex-nowrap items-center gap-2">
					{runsQuery.updatedAt && <span className="resource-table-updated whitespace-nowrap text-label text-fg-muted" title={tc("dataTable.updatedAt", { time: formatTime(runsQuery.updatedAt) })}>{tc("dataTable.updatedAt", { time: formatClock(runsQuery.updatedAt) })}</span>}
					<ZButton iconOnly variant="tertiary" className="[&_svg]:size-4!" aria-label={tc("dataTable.refresh")} onClick={() => { void runsQuery.refetch(); void metaQuery.refetch(); }}><ConsoleIcon.refresh /></ZButton>
					<ZButton iconOnly variant="tertiary" className="[&_svg]:size-4!" aria-label={tc("resourceTable.settings")} onClick={() => setSettingsOpen(true)}><ConsoleIcon.settings /></ZButton>
				</div>
			</div>
			<ResourceTable<BenchmarkRun>
				tableId="evaluations"
				rowKey="id"
				data={runs}
				columns={columns}
				loading={initialLoading}
				error={runsQuery.error || metaQuery.error}
				onRefresh={() => { void runsQuery.refetch(); void metaQuery.refetch(); }}
				updatedAt={runsQuery.updatedAt}
				toolsInHeader
				settingsOpen={settingsOpen}
				onSettingsOpenChange={setSettingsOpen}
				emptyDescription={t("list.empty")}
				emptyAction={emptyAction}
				emptyActionClassName="w-full"
				rowSelection={{ selectedRowKeys: selected, onChange: (keys) => setSelected(keys.map(Number)), getCheckboxProps: (run) => ({ disabled: !selected.includes(run.id) && selected.length >= 5 }) }}
			/>
		</div>
		{meta && <BenchmarkWizard open={open} meta={meta} deployments={targets.deployments} nodes={targets.nodes} onSearchDeployments={targets.searchDeployments} onSearchNodes={targets.searchNodes} preset={preset} onClose={closeWizard} onCreated={(run) => { closeWizard(); void runsQuery.refetch(); navigate(`/evaluations/${run.id}`); }} />}
	</div>;
}

// QueueStatus is a queued run's status: its place and the runs it waits
// for, as the server listed them ("Queued · #2 · waiting for <run>"). Each
// blocker's kind of conflict is in the tooltip.
function QueueStatus({ run, tag, kindLabel }: { run: BenchmarkRun; tag: ReactNode; kindLabel: (kind: string) => string }) {
	const { t } = useTranslation("evaluations");
	const queue = run.queue!;
	const blockers = (queue.blockers ?? []).map((blocker) => t("list.queueBlocker", { name: blocker.run_name.trim() || `#${blocker.run_id}`, kind: kindLabel(blocker.kind) }));
	const text = <span className="text-fg-muted">{t("list.queue", { position: queue.position, blockers: queueBlockersText(run, t) || "—" })}</span>;
	return <span className="inline-flex flex-wrap items-center gap-1">
		{tag}
		{blockers.length ? <HintTooltip content={<span className="whitespace-pre-line">{blockers.join("\n")}</span>}>{text}</HintTooltip> : text}
	</span>;
}

function verdictSummary(run: BenchmarkRun, t: TFunction) {
	const verdict = run.verdict;
	const point = bestPoint(run);
	if (!verdict) return "—";
	if (verdict.kind === "saturated") return point ? `${t("list.verdict.saturated", { concurrency: verdict.saturation_concurrency })} · ${format(point.output_tput)} tok/s` : t("list.verdict.saturated", { concurrency: verdict.saturation_concurrency });
	if (verdict.kind === "truncated") return <Tag color="orange">{t("list.verdict.truncated", { headroom: format(verdict.headroom_pct) })}</Tag>;
	if (verdict.kind === "sla_met") return t("list.verdict.slaMet", { concurrency: verdict.sla_max_concurrency });
	if (verdict.kind === "sla_none") return <Tag color="orange">{t("list.verdict.slaNone")}</Tag>;
	if (verdict.kind === "grid_done") return point ? `${t("list.verdict.gridDone")} · ${t("list.verdict.highest", { value: format(point.output_tput) })}` : `${t("list.verdict.gridDone")} · ${t("list.verdict.points", { count: run.progress?.point_count ?? run.progress?.point_total ?? 0 })}`;
	return point ? t("list.verdict.partial") : t("list.verdict.failed");
}
