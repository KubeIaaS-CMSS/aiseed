# 监控读路径数据源切换：实施计划

依据：[ADR 0085](../adr/0085-metrics-read-source-switch.md)（决策来源，含背景与取舍）、[ADR 0084](../adr/0084-metrics-sidecar-forward-to-victoriametrics.md)（转发器现状与被修订的边界）。
日期：2026-12-02 · 状态：待实施（各阶段开工时按 check-change-record 规则单独记录）

本文是该 ADR 的实施分解。每阶段可独立交付、独立回滚；阶段间用「验收门」衔接，未过门不进下一阶段。

## 现状锚点（实施前已核实）

| 事实 | 位置 |
|---|---|
| `tsdb.Store` 是接口，读路径全部以它为参数注入 | `internal/server/tsdb/tsdb.go:57-72` |
| `monitor`/`monitorapi` 的 store 形参类型 | `monitor/inputs.go:115`（`TSDB tsdb.Store`）等 |
| `onSamples` 在 `applyQuantiles` 之前 | `obsingest/metrics.go:126-128` |
| 监控页读折叠后 quantile gauge | `monitor/overview_service.go:291-305`（`filterQuantile`） |
| 转发器（旁路，有界队列+丢批） | `internal/server/metricforward/` |
| `obsingest.Open` 是唯一构造入口 | `obsingest/pipeline.go:112`；app 装配点 `app/app.go:206`、`app/diagnostics.go:119` |
| 读路径指标名清单（~40 个） | `monitor`、`monitorapi`、`app/observability.go` 中 grep `"aiseed_` 汇总 |
| VM instant query 被 latencyOffset 挡 | 实测（2026-12-02），`QueryLatest` 必须走加宽 query_range |

## 阶段 1：补全镜像（折叠后钩子）

**目标**：VM 里拥有 `metrics.db` 的完整读形状——监控页要读的每条序列都能在 VM 查到。

**改动**：

1. `obsingest/pipeline.go`：`Pipeline` 增加 `onQuantileSamples func([]tsdb.Sample)` 与对应 setter（对称于 `OnSamples`，`pipeline.go:170-172`）。
2. `obsingest/metrics.go` `writeMetricsBatch`（126-128 行处）：`applyQuantiles` 的输出同时喂 `tsdb.WriteBatch` 与新钩子；原 `onSamples` 不动（原始 `_bucket` 继续旁路转发）。
3. `app/metric_forward.go` 装配处：`fwd.Observe` 同时挂 `OnSamples` 与 `OnQuantileSamples`。
4. 契约测试（新文件 `metricforward/mirror_contract_test.go`，或按包纪律放 `obsingest` 侧）：写一批带 `_bucket`/`_sum`/`_count` 的样本 → 断言 VM 收到原始样本 **和** 折叠后的 `quantile=0.5/0.95/0.99` gauge。

**验收门**：真 VM（docker）起容器，灌入含直方图的样本批次；对读路径 40 个指标名逐一 `query_range`，凡 SQLite 能答的序列 VM 必须同样能答（允许时间戳对齐差异，不允许序列缺席）。

**预算**：无新第三方依赖；`obsingest` 与 `metricforward` 各 +1 钩子/测试文件，不触发拆分线。

## 阶段 2：`tsdbvm` 读适配器 + `shadow` 形态

**目标**：`tsdb.Store` 的 VM 读实现存在且语义正确，shadow 形态开始生产浸泡。

**改动**：

1. 新叶子包 `internal/server/tsdbvm/`：
   - `QueryRange`：matchers → MetricsQL 相等选择器；step 桶取最后值（对齐 SQLite 语义 `tsdb_test.go:141` 的用例）；
   - `QueryLatest`：`query_range`，窗口 `[now-2×latencyOffset, now+latencyOffset]` 类似加宽，取每序列尾点；**禁止 instant query**；
   - `Retain`/`Close`：no-op；
   - `combined` 组合实现：`WriteBatch` 委托 SQLite store，读方法走 VM——`vm` 形态注入的是它，不是裸 `tsdbvm`；
   - HTTP 经 `outbound.SafeTransport`；端点/鉴权读 settings（复用 0084 的 `metrics_forward` 设置存储与加密通道）。
2. 契约测试共享：把 `tsdb/tsdb_test.go` 中的语义用例（bucketing 取尾值、空结果 marshaling、seek/scan 一致、instance/deployment 过滤）抽为 `tsdb.Contract`（一个用例表函数），`tsdbvm` 用 docker VM（`go:build docker` 标签，同仓库 `l2` 惯例）跑同一套断言。
3. `app.Config` 增加枚举 `MetricsReadSource`（`sqlite` 零值 / `vm` / `shadow`）；`server.yaml` 可配，启动装配生效，不热切换。
4. 装配工厂（`app/observability.go` 内部函数，不新增 `app` 文件则不触碰 `app_*` 预算）：
   - `sqlite`：现状不动；
   - `shadow`：真值 SQLite，另起 VM 读协程对比（采样对比：同 metric+window 双查，值差异超容差打 `slog` warn，计数进 `/metrics`：`aiseed_metrics_shadow_diverge_total`）；
   - `vm`：注入 `tsdbvm.Combined`（写 SQLite、读 VM）。
5. UI 徽标：监控页数据源标识（server 下发状态字段），只读；VM 不可达时降级提示。前端改动进 `ui/src/pages` 对应监控组件，文案进 i18n。

**验收门**：
- `tsdbvm` 过全套契约测试（docker VM）；
- shadow 形态在一个常驻环境（如本开发机或测试集群）连续运行 ≥3 天，`aiseed_metrics_shadow_diverge_total` 增长速率 < 1%（窗口对齐差异之外无口径差）；
- 手动：监控页（overview / deployment / latency / signals）在 shadow 下视觉无差异。

**预算**：`tsdbvm` 新包无第三方依赖；`app_*` 结构预算如被新文件触碰需登记（工厂放 `app/observability.go` 内部函数，不新增 `app` 文件则不触碰预算）。

## 阶段 3：`vm` 形态投产（HA 部署）

**目标**：HA 部署（ADR 0083 落地时）监控读直接走 VM；单机默认仍是 `sqlite`（代码零值不动，HA 部署在 `server.yaml` 显式配 `vm`）。

**改动**：

1. 转发器可靠性升级（仅 `vm` 形态激活的路径）：磁盘 spool（数据目录下 spool 文件，有界）+ 阻塞/重试替代丢批；降级状态可见（`/metrics` 与设置卡片）。
   - 实现位置：`metricforward` 包内由装配按 `MetricsReadSource` 形态选择队列策略（`sqlite`/`shadow` 用 0084 的有界队列，`vm` 用磁盘 spool），不另起包。
2. 监控 API 窗口上限放开：`vm` 形态下逐端点核对 `sinceMS` 截断常量（`monitor` 各窗口函数），放开到 VM 保留期。
3. `server.yaml` 文档与设置卡片的形态说明（部署形态决策，非用户偏好）。
4. HA 部署文档：`docs/how-to/` 增「监控数据源配 VM」段落。

**验收门**：
- `vm` 形态端到端：部署一个真实例 → 监控页各图表有数据 → 杀 VM 容器 → 监控页出现降级提示、恢复后自动续上；
- 转发器宕机演练：spool 在 VM 重启期间积压、恢复后补发，`dropped` 计数为 0；
- fleet 规模用例（`AISEED_FLEET_NODES=200` churn）在 `vm` 形态下跑过（读路径换后端是 fleet 守门路径触及的改动）。

**前置**：ADR 0083 的 HA 部署形态实际开工。单机用户在阶段 2 结束后随时可显式配 `vm`，不等本阶段。

## 阶段 4：砍 `metrics.db`（`vm` 形态专属）

**目标**：`vm` 形态下 SQLite 观测库退役，单机 `sqlite` 形态保留。

**改动**：

1. `openObservability`（`app/app.go:206`、`app/diagnostics.go:119`）按形态分支：`vm` 形态不再开 `metrics.db`（`logs.db`、`ux.db` 照开——不在范围）；
2. `obsingest` 在 `vm` 形态下的写路径短路（`tsdb.WriteBatch` no-op 化或直接不构造 SQLite store）；
3. `data_retention.yaml` 的 `metrics` 段随 `vm` 形态移除（保留期归 VM `-retentionPeriod`）；
4. ADR 0084 标注「旁路转发器在 `vm` 形态下退役」，ADR 0083 阶段 1 的观测外置工作流标记完成（读侧）；
5. 迁移说明：从 `sqlite` 切 `vm` 的数据不迁移（72h 窗口数据，VM 从切换时刻起积累；如需保留历史，切换前先开 shadow 让 VM 提前镜像）。

**验收门**：`vm` 形态下 `data/` 不再出现 `metrics.db`；全部监控 API 过契约测试；`sqlite` 形态回归测试全绿（零值承诺不破）。

## 依赖与风险

- **外部依赖唯一新增**：运行时对 VM 的网络依赖（`vm`/`shadow` 形态）。SQLite 形态零变化。
- **最大的坑（已踩）**：VM `latencyOffset` —— instant query 查不到刚导入样本，`QueryLatest` 必须加宽窗口。
- **双正确性面**：shadow 存续期间 SQLite 与 VM 两条读路径都要正确；用共享契约测试压住，阶段 4 后 SQLite 读路径冻结。
- **logs.db / ux.db 明确不动**：它们不走 `onSamples`，砍不掉，本计划不触碰。

## 工作量汇总

| 阶段 | 估时 | 备注 |
|---|---|---|
| 1 折叠后钩子 | 1~1.5 d | 含契约测试与真 VM 验证 |
| 2 tsdbvm + shadow | 3~4 d | 契约共享重构 + 工厂 + 徽标 |
| 3 vm 默认（HA 形态） | 2~3 d | 可靠性升级 + 窗口放开，可等 HA 开工 |
| 4 砍 metrics.db | 1~2 d | 条件分支为主 |
| 合计 | **7~10 d** | 阶段 3 可无限期后置不阻塞前两阶段 |
