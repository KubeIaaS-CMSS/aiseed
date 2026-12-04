# ADR 0085: 监控指标只有 VictoriaMetrics 一个存储

日期：2026-12-02 起草 · 2026-12-03 重写为单存储形态 · 状态：已接受（已实施）
关联：取代本文早期「三态读源开关」草案（理由见背景末段）；修订 [ADR 0084](0084-metrics-sidecar-forward-to-victoriametrics.md) 的「主存储不动」边界——转发器升格为唯一写入器；与 [ADR 0086](0086-logs-store-victorialogs-and-ui.md) 同构（日志侧同样是单存储直切）；履行 [ADR 0083](0083-ha-via-external-store-and-leases.md) 阶段 1 的指标外置部分，但**不再以「零值 = 单机 SQLite」为前提**（见决策 6 对 0083 的显式修订）。

## 背景

控制台的监控读路径（`monitor` / `monitorapi` / `experience_history` / `pdverify`，约 40 个指标名）走 `tsdb.Store` 接口。该接口本就是为换后端预留的：包注释原文写「isolates the storage backend so a Prometheus or VictoriaMetrics implementation can replace the SQLite one later without touching callers」，全部读调用方均已核实以 `tsdb.Store` 注入。

`metrics.db`（SQLite）作为控制台监控存储有三个先天限制：**72h 保留**（`metrics_retention` 决定）、**无标准查询面**（外部系统只能调内部 JSON API，Grafana 接不上）、**单文件生命周期成本**（retention 清理、WAL、随数据目录膨胀；HA 形态下多实例无法共享）。

ADR 0084 已把指标旁路镜像进 VM 并验证可行；本文早期草案选择了「三态开关（sqlite 零值 / vm / shadow 浸泡）」以求单机零外部依赖。**该草案已被放弃**，理由是三条实践反馈：

1. **两种形态共存要付双份成本**：`Combined`（写 SQLite 读 VM）让每次写入多一次本地事务，`shadow` 对比器需要维护采样与容差，三态枚举让每条读路径都要问「现在是哪个形态」。这些成本换来的只是「单机不依赖 VM」这一条，而该条的价值在部署形态统一后为零。
2. **shadow 浸泡的收益被高估**：指标双读对比确实可精确比较（不像日志的双读永为伪差异），但 soak 三天的结论只是「VM 能答 SQLite 的答案」——这一点用**共享契约测试 + 真 VM 容器**就能确定性地证明，不需要在生产环境等三天。契约测试已落地（`tsdb/contract.go`，SQLite / fake VM / 真 VM 三层同跑）。
3. **单一存储让可靠性模型变清晰**：VM 是唯一存储时，「写丢了就是永久丢了」这个事实逼迫写入路径做正确的事（重试、spool、可见降级）；而在「有本地兜底」的形态下，丢批被合理地忽略，等到真切成主存储时才发现可靠性从未被认真对待。

因此本决策与 ADR 0086 的日志侧收敛为同一形状：**只有一个存储，没有开关，没有回退，没有 shadow。**

## 决策

**1. VictoriaMetrics 是监控指标的唯一存储。`metrics.db` 退役，不再打开。**

没有 `sqlite` 读形态，没有 `shadow` 对比形态，没有 `Combined` 组合 Store。装配层读 `server.yaml` 的 VM 端点配置，**存在即注入 `tsdbvm`，不存在即启动失败并明示需要配置**——指标没有「零值降级到本地」的合法形态，与日志侧（0086 决策 1）同一原则。

切换前的正确性由共享契约测试承担（决策 4），不靠线上双读兜底。

**2. 写路径：`obsingest` 的直接写入目标改为 VM；`metricforward` 退役为主存储写入器。**

- `obsingest.writeMetricsBatch` 折叠后的样本仍调 `tsdb.WriteBatch`，但注入的是 `tsdbvm` 的写实现（`/api/v1/import` JSON line，零新依赖，编码复用 `metricforward` 已验证的实现）——写与读同一个包、同一个端点、同一份鉴权配置，没有第二条路径。
- `onQuantileSamples` 钩子保留：`opsstats` 等本地消费者仍需要折叠后样本（长期统计是本地聚合，不进 VM）。
- `metricforward` 包的**旁路身份取消**：它曾把副本发往 VM，现在 `tsdbvm` 自己就是写入器，双份写入没有意义。该包的能力（JSON line 编码、重试与 Retry-After、SafeTransport）**迁入 `tsdbvm`**，包本身退役（删除或退化为 `tsdbvm` 内部的私有实现）。
- 设置项 `metrics_forward` 的语义变为「指标存储端点」：不再有 `enabled` 开关（存储是必需的），端点与鉴权 header 照旧加密存 settings。UI 设置卡片从「转发」改为「指标存储」，不再有开关。

**3. 新叶子包 `internal/server/tsdbvm` 完整实现 `tsdb.Store`（读与写）。**

- `WriteBatch` → `/api/v1/import`：JSON line，`__name__` 承载指标名，毫秒时间戳。写失败即返错——调用方（`obsingest` 的批次循环）负责重试与降级可见性（决策 5）。
- `QueryRange` → `/api/v1/export`：**不用 `query_range`**。实测证明 `query_range` 的 rollup 会对缺失点做 ephemeral 前值填充、并有 `-search.latencyOffset` 的成熟门槛，两者都与 SQLite「窗口内原始样本、每桶取尾值」的语义不符；`export` 返回原始样本，语义唯一对齐，且毫秒时间戳与 `import` 对称。
- `QueryLatest` → 同样走 `export` 的加宽窗口取尾点。
- `Retain` → no-op：保留期是 VM 部署参数（`-retentionPeriod`），读侧与写侧都不承担生命周期责任。
- HTTP 经 `outbound.SafeTransport`（SSRF 校验），端点与鉴权读 settings。

**4. 正确性由共享契约测试守护，而不是线上双读。**

`tsdb/contract.go` 的 `ContractCases` 是两个实现的共同断言：分桶取尾值、空结果 marshal 为 `[]`、`QueryLatest` 的 since/asOf 边界、matcher 精确过滤等。SQLite 实现作为**语义参照**继续被测试（`OpenSQLite` 保留给测试与未来迁移工具），`tsdbvm` 在 fake 与真 VM 容器（`docker` 标签）上跑同一套。

两条**明确排除**的契约条目（已在 `contract.go` 注释中记录理由）：空 Points 序列（VM export 无独立序列目录，且读路径 `len==0 || Points==0` 等价处理）、`Retain`（无生命周期责任）。

**5. 写入可靠性：重试 + 磁盘 spool + 可见降级。**

VM 是唯一存储，因此：

- 瞬时失败（连接失败、429/502/503/504）**必须重试**，遵循 VM 的 `Retry-After`；
- 重试耗尽后写入**磁盘 spool**（数据目录下，有界），后台 goroutine 持续补发；
- spool 满或 spool 写失败才丢弃，且丢弃**必须可见**：`/metrics` 计数（`aiseed_metrics_write_dropped_total`）+ 设置页降级状态 + 监控页提示；
- `obsingest` 的批次队列语义不变（不阻塞 ingest 调用方），但「队列满丢批」从「可接受」变为「必须告警的故障」。

**6. 对 ADR 0083 的显式修订：观测外置不再是「阶段 1 的可选外置」，而是单机形态本身就有的外部依赖。**

0083 原文承诺「`app.Config` 零值仍是单机 SQLite，社区版与单机部署不受任何影响」。本决策**推翻这条对指标的承诺**：单机部署同样需要一个 VM 实例（推荐与 server 同机部署）。理由：维护两套指标存储的成本（双形态、双契约、双告警口径）高于一个本地容器的运维成本；且日志侧（0086）已确立同一方向，指标侧跟随可让「观测存储」整体只有一个心智模型。

0083 对**状态存储**（`store` 的 runtime/lease）的零值承诺**不受影响**——那是 SQLite 另一个用途，本决策不触碰。

## 取舍

1. **单存储 vs 三态开关（选单存储，推翻早期草案）。** 见背景三条反馈。取舍掉的是一部分「单机下载即可用」的体验，换来的是单一心智模型、单一可靠性模型、不再需要维护两套读路径。
2. **`export` vs `query_range` 做读（选 `export`）。** `query_range` 是给画图用的（rollup + ephemeral 填充 + 成熟门槛），`export` 是给「取原始样本」用的；控制台的读语义要求后者。代价是 `export` 无步长聚合，分桶在客户端做（已在适配器里，契约测试覆盖）。
3. **写侧直写 VM vs 保留 `metricforward` 旁路（选直写）。** 两者都发往同一端点，旁路存在只会带来「谁是主存储」的歧义与双份队列。`metricforward` 的能力迁入 `tsdbvm`，包退役。
4. **重试 + spool vs 直接丢批（选前者）。** 唯一存储下丢批等于数据永久丢失；spool 复杂度集中在 `tsdbvm` 一个包内，且有界、可观测。
5. **契约测试 vs 生产 shadow 浸泡（选契约测试）。** soak 三天的结论可用真 VM 容器的契约测试确定性得到；把等待换成断言，是更强的保证。

## 后果

- `metrics.db` 不再打开（`app/app.go`、`app/diagnostics.go` 的 `openObservability` 分支移除 metrics 部分）；`data/` 下不再出现该文件。存量文件由运维删除，**不迁移**（72h 窗口数据，价值密度低；与 0086 对日志的取舍 5 同一判断）。
- `data_retention.yaml` 的 `metrics` 段退役（保留期归 VM `-retentionPeriod`）；`metrics_retention` 配置项对指标失效（日志侧沿用）。
- `metricforward` 包退役，能力迁入 `tsdbvm`；ADR 0084 标注「旁路转发器已被 0085 取代，写入器统一为 `tsdbvm`」。
- 设置项 `metrics_forward` 从「可选旁路转发」变为「必需的指标存储端点」，`enabled` 字段废弃；UI 设置卡片改为「指标存储」，配置缺失时监控页与设置页都明示「未配置」。
- 监控页去掉数据源徽标（只有一种形态，徽标无信息量）；改为在 **VM 不可达时**显示降级提示（这与 0086 的日志页处理一致）。
- 监控 API 窗口上限为 30 天（`monitorWindowMax`，与 VM 的保留期 `retentionPeriod` 配置对齐），不再受旧 72h 保留约束；`/monitor/*` 预设档位与 picked range 都以 30 天封顶，`/api/v1/metrics/query` 的任意窗口由 VM 保留期兜底。逐端点核对已完成：图表路由、`/monitor/series`（响应体积上限另有 64 序列 / 20000 点）、`/api/v1/metrics/query` 均无 72h 残留。
- 新架构预算：`tsdbvm` 包不引第三方依赖（`go.mod` 直接依赖数不变）——JSON line 编码用 `encoding/json`，与 `metricforward` 现状一致。
- `tsdb.OpenSQLite` 保留（契约测试的语义参照实现 + 未来迁移工具），但**不进主装配**。

## 实施状态

已落地。`tsdbvm` 读侧（`export`）与写侧（`import` + 重试 + 磁盘 spool）、`tsdb` 共享契约（SQLite / fake VM / 真 VM 三层同跑）、`obsingest` 注入（`metrics.db` 不再打开）、`metricforward` 包退役、设置语义调整（无 `enabled`，端点 + header）、`metrics_victoriametrics_url`（server.yaml 部署默认值，settings 里保存的端点优先，都空拒绝启动）、监控页数据源徽标移除、设置页「指标存储」卡片、部署文档（how-to/deploy-victoriametrics.md）、监控 API 窗口上限逐端点核对完成（30 天：preset 档位补 `720h`，picked range 与 step 下限沿用 `monitorWindowMax` / `defaultMonitorStep`）。
