# 指标存储切换为 VictoriaMetrics 单一存储：实施计划

依据：[ADR 0085](../adr/0085-metrics-victoriametrics-only.md)（决策与取舍）、[ADR 0086](../adr/0086-logs-store-victorialogs-and-ui.md)（同构的日志侧先例）。
日期：2026-12-03 · 状态：已完成（A/B/C/D 全部落地）

> 本文取代 2026-12-02 的「三态读源开关」四阶段计划。旧计划的阶段 1（折叠后钩子）、阶段 2（`tsdbvm` 读侧 + shadow）已落地并被本计划吸收——其中 shadow 对比器**随三态草案一并作废**（决策 5：契约测试取代生产 soak）。

## 现状锚点

| 事实 | 位置 |
|---|---|
| `tsdb.Store` 是接口，写 1 方法读 2 方法 | `internal/server/tsdb/tsdb.go:56-72` |
| `obsingest` 唯一写入点 | `obsingest/metrics.go:126-133`（`writeMetricsBatch`） |
| 折叠后钩子已存在 | `obsingest/pipeline.go`（`OnQuantileSamples`） |
| `tsdbvm` 读侧已实现（`export`） | `internal/server/tsdbvm/store.go` |
| 共享契约三层同跑已落地 | `internal/server/tsdb/contract.go` |
| `metricforward` 现有能力（JSON line、重试、SafeTransport） | `internal/server/metricforward/{forward,encode}.go` |
| `obsingest.Open` / `OpenWithLogs` 构造入口 | `obsingest/pipeline.go:118,142` |
| 装配点 | `app/app.go`（`openObservability`）、`app/diagnostics.go` |
| 设置存储与 API | `store.MetricsForward`、`app/metric_forward.go`、`api` 的 metrics-forward 三件套 |

## 阶段 A：`tsdbvm` 补齐写侧 + 可靠性

**目标**：`tsdbvm` 成为完整的 `tsdb.Store`（读写），可靠性达到「唯一存储」标准。

1. `tsdbvm` 新增 `WriteBatch`：`/api/v1/import`，JSON line 编码（从 `metricforward/encode.go` 迁入，`vmLine` 结构不变），gzip 压缩。
2. 重试与分类（迁入）：连接失败/429/502/503/504 可重试，遵循 `Retry-After`；其余为终态失败。退避上限沿用 `metricforward` 的 `Options`。
3. **磁盘 spool**：重试耗尽后写入 `data/metric-spool/`（有界，按大小或时长切文件），后台 goroutine 持续补发，成功后删除。spool 满才丢弃并计数。
4. 计数：`aiseed_metrics_write_forwarded_total` / `_retried_total` / `_spooled_total` / `_dropped_total`；降级状态可查（供设置页）。
5. `Close`：停收新批 → 尽力发完队列与 spool → 退出（有界等待）。

**验收门**：
- fake VM 单测：瞬时失败重试成功、终态失败进 spool、spool 补发成功、spool 满丢批计数；
- 真 VM（docker）：正常写入可查回；杀容器 → 写入进 spool；恢复 → spool 清空、数据补齐。

## 阶段 B：`obsingest` 写 VM + `metricforward` 退役

**目标**：主写入路径直连 `tsdbvm`，不再有旁路副本。

1. `obsingest.Open` 增加 metrics 注入变体（`OpenWithStores` 或扩展 `Stores`），metrics store 由装配传入 `tsdbvm`，`metrics.db` 不再打开。
2. `writeMetricsBatch` 不变（仍调 `tsdb.WriteBatch`），`onQuantileSamples` 保留（opsstats 等本地消费者需要）。
3. `metricforward` 包删除；`app/metric_forward.go` 的 `metricsForwardService` 改为「指标存储配置」服务：无 `enabled`，只存端点与 header；`tsdbvm` 从其读取配置。
4. 设置 API：`dto.MetricsForward` 去掉 `Enabled`（保留字段以兼容旧客户端？——**不保留**，本决策无灰度期；前端同步改）。
5. 启动语义：未配置端点 → **启动失败**并明示「指标存储未配置」（与 0086 日志一致）。

**验收门**：
- 未配置端点时 server 拒绝启动且错误信息可操作；
- 配置后：agent 上报 → `/metrics` 与监控页都能看到；`data/` 下无 `metrics.db`；
- 全部监控 API 契约测试绿；`obsingest` 包测试绿（注入 fake store）。

## 阶段 C：读路径收尾（窗口上限、降级提示、UI）

1. 监控 API 窗口上限为 **30 天**（用户决策：不再对齐"VM 保留期可任意长"的表述）。逐端点核对结论：picked range 上限 `monitorWindowMax = 30d` 与 `/api/v1/metrics/query`（无上限，VM 保留期兜底）本就满足；缺口是 preset 档位只到 `168h`，补 `720h` 档位（前端 `monitorRange.ts`、i18n、后端 `monitorRanges` + `defaultMonitorStep` 3h bucket）。
2. 监控页：去掉「数据源徽标」（只有一种形态），改为 VM 不可达时的降级提示（读失败时展示，与日志页一致）。
3. 设置页：从「转发设置」改为「指标存储」——端点、鉴权 header、测试连接；无开关。
4. `data_retention.yaml` 的 `metrics` 段与 `metrics_retention` 对指标失效；保留期说明指向 VM `-retentionPeriod`。

**验收门**：监控页在 VM 正常/不可达两种状态下的截图与文案核对（中英）；`tsc -b` + i18n-check + 组件测试绿。

## 阶段 D：清理与文档

1. 删除 `tsdb` 的 SQLite 实现？——**不删**：保留为契约测试的语义参照（`OpenSQLite` 不进主装配）。`tsdb.OpenSQLite` 与 `schema.go` 保留，包注释标注「非生产路径，契约参照与迁移工具用」。
2. `docs/how-to/`：新增「部署 VictoriaMetrics 并配置指标存储」（单机与 HA 同一份）。
3. ADR 0084 标记「已被取代」；0083 阶段 1 的指标部分标记完成。
4. 存量 `metrics.db`：不迁移，文档说明可手动删除。

**验收门**：`go build ./...`、`go vet`、架构门禁（预算登记）、全仓测试基线不退化。

## 风险

- **spool 盘占用**：必须设上限（默认建议 2GiB 或 24h 数据量，取小者），超限丢最旧批次并计数。
- **spool 补发与实时写入的顺序**：补发先于新批（避免旧数据被新数据覆盖同一时间戳时的语义混乱）；同一序列同一时间戳重复写入是幂等的（VM 按最后写入取值）。
- **启动失败的可操作性**：错误信息必须给出配置项名与示例值，否则用户会以为是 bug。
- **`export` 大窗口查询**：监控页最长窗口若放到 30 天，`export` 返回原始样本量可能很大——需实测后决定是否对超长窗口改走 `query_range`（rollup 语义不同，需在契约里另立条目）。**这是已知未决项，阶段 C 实测后回填。**

## 工作量

| 阶段 | 估时 |
|---|---|
| A 写侧 + spool | 2~3 d |
| B 注入与退役 | 1~2 d |
| C 读路径收尾 | 1~2 d |
| D 清理与文档 | 0.5~1 d |
| 合计 | **4.5~8 d** |
