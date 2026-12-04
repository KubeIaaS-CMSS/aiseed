# ADR 0084: 指标旁路转发到 VictoriaMetrics，主存储路径不变（已退役，历史记录）

日期：2026-12-01 · 状态：已被 [ADR 0085](0085-metrics-victoriametrics-only.md) 取代，旁路机制已退役（2026-12-03：VM 成为指标唯一存储，`tsdbvm` 同时是读与写的实现，旁路转发器删除；本 ADR 的 JSON line 编码、重试与 Retry-After、SafeTransport 等能力迁入 `tsdbvm`。**下文「主存储路径不变」「metrics.db 照写」「72h 保留」等均为当时的历史决策，已不成立，仅为历史与能力清单保留；现行架构以 0085 为准**）
关联：前置认知 [ADR 0064](0064-telemetry-stream-on-the-data-lane.md)（遥测流与入库链路）；与 [ADR 0083](0083-ha-via-external-store-and-leases.md) 阶段 1（观测外置）**互补不竞争**，边界见取舍第 3 条；消费 [ADR 0046](0046-gateway-request-traces.md) 建立的导出器骨架模式（有界队列、退避重试、SafeTransport、设置热切换）；观测语义沿用 [ADR 0043](0043-health-by-probe-not-rules.md)（健康由探测判定，转发器不做阈值告警）；本 ADR 的旁路定位由 [ADR 0085](0085-metrics-victoriametrics-only.md) 取代——指标只有 VM 一个存储，写入器统一为 `tsdbvm`。

## 背景

平台的监控指标目前只有一个去处：agent 每 10 秒采集（GPU 卡、dGPU 切片、宿主机、引擎四类），经遥测流（ADR 0064）汇到 server 的 `obsingest`，单写协程批量写入 `metrics.db`（自研 SQLite 时序库），默认保留 72 小时，供 UI 图表与 `/api/v1/metrics/query` 读取。

这个形态对「平台自身看盘」是够的，但它把三件事捆在了一起：

1. **保留期短**：72 小时是 UI 交互窗口的量级，不是容量规划、趋势分析、事后审计的量级。加长 `metrics.db` 的保留就是把行数堆进单文件 SQLite，与它的定位（轻量内嵌）相悖。
2. **没有标准查询面**：外部系统（Grafana、容量报表、告警栈）要用这些数据，只能逐个调内部 JSON API 再自行组装，没有 PromQL/MetricsQL。
3. **HA 形态下缺口**：ADR 0083 阶段 1 计划把观测外置到 VM/VictoriaLogs，但那是「替换主存储」的路线，落地前的单机用户没有低成本尝鲜路径；落地后，单机 SQLite 形态也需要一个出口把数据送过去。

现成的插入点已经存在：`obsingest.Pipeline.OnSamples` 回调在每个指标批次写库**之前**被调用，当前唯一消费者是长期统计（`opsstats`）。给 VM 转发器做第二个消费者，与既有用法同构。

协议侧已核实（2026-12-01，VictoriaMetrics 官方文档）：单机版接收端点为 **`/api/v1/import`**（JSON line 格式），每行 `{"metric":{"__name__":...,"<label>":...},"values":[...],"timestamps":[...]}`，支持 `Content-Encoding: gzip`，官方建议每批数千行；`vmagent` 同样能收该端点（后续要加分发拓扑时无需改发送端）。VM 不支持 OTLP streaming 写入，不支持将指标名放平为顶层字段的简写。

## 决策

**1. 形态：旁路（fan-out），不是替换。转发器挂在 `obsingest.OnSamples` 上，`metrics.db` 照写、UI 照读、72h 保留不变。**（2026-12-02 修订：此边界在 `sqlite`/`shadow` 形态下不变；当 ADR 0085 的 `vm` 读形态启用时，转发器升格为主存储写入器，可靠性模型见 0085 决策 5。另：`onSamples` 位于 `applyQuantiles` 之前，转发的是原始 `_bucket`；折叠后 gauge 的补全由 ADR 0085 决策 2 承接。）

转发失败只损失「VM 侧副本」，不损失任何主数据——主库还在，这与平台遥测哲学（队列满丢批不阻塞、入库反压不丢）方向一致。转发器没有数据可靠性责任，因此不需要 WAL、重放、exactly-once：**有界内存队列 + 满则丢批计数**就是正确语义。

**2. 位置：server 侧单点转发，agent 零改动。**

agent 只有到 server 的一条出站连接（安全基点），让 N 个 agent 各自 remote-write VM 违背无入站原则且多 N 条连接的运维面。指标已全部汇到 `obsingest`，且 `deployment` 标签回填、直方图→分位数的折叠都在 server 侧完成——在汇聚点分流，转发出去的是加工后的完整数据。

**3. 协议：VM `/api/v1/import`（JSON line），不引任何新依赖。**

`tsdb.Sample{Metric, Labels, Value, TimeMS}` 到 JSON line 是逐字段映射（`Metric`→`__name__`、`Labels`→平铺 label、`Value`→`values[0]`、`TimeMS`→`timestamps[0]`，毫秒对毫秒），stdlib `encoding/json` 即可编码。第一版每行一个样本，不追求同序列合并多值行。

**不选 remote-write**（`/prometheus/api/v1/write`）：需要 prompb protobuf 生成代码 + snappy 依赖，违背仓库 16 个直接依赖的纪律；换来的只是「标准协议」名义。VM jsonline 端点同样官方支持、文档完备、vmagent 兼容，未来要换后端（如自建 Prometheus 只认 remote-write）时只换编码器，队列与重试骨架复用。

**4. 可靠性模型：复用 traceexport 骨架。**

- 有界队列（`chan []tsdb.Sample`），满则丢整批 + 计数，`Observe` 永不阻塞（`onSamples` 在 ingest 协程上，阻塞它会拖慢入库）；
- 单发送协程：批量聚合（窗口约 1s 或达 500 样本）→ gzip（可选）→ POST；
- 退避重试：429/502/503/504 与网络不可达按 `Retry-After` 有限重试，其余丢弃计数——与 traceexport 处理 collector 的语义完全一致；
- HTTP 走 `outbound.SafeTransport`（SSRF 校验）；
- 配置存 settings 表新 key（开关/URL/批量参数），`Configure` 原子热切换，不重启;
- 自身可观测：exported/dropped/failed/last_error 计数暴露到 `/metrics` 与状态 API，并设「测试发送」端点——三件套照抄 `telemetry_export` 的 API 形状。

**5. 落地形态：新叶子包 `internal/server/metricforward`，app 只做装配。**

包不依赖 store/api（`onSamples` 的样本已是 `[]tsdb.Sample`，类型来自 `tsdb` 包），app 侧接线三行：构造、`OnSamples` 挂回调、设置装载。符合「三个枢纽不再长胖」与叶子包纪律。不触碰 fleet 守门路径（obsingest 批处理协程已脱离 hub 读循环）。

## 取舍

1. **转发器内置 vs 外部 vmagent 抓取（选内置）。** vmagent 抓 `/metrics` 零改动，但那个端点只有网关自身计数，agent 的全量节点指标不在其上——抓了也白抓。等 ADR 0083 阶段 1 落地、`tsdb.Store` 有 VM 实现后，「主存储即 VM」时转发器自然退役，两条路线在阶段 1 汇合。
2. **remote-write 协议 vs VM jsonline（选 jsonline）。** 见决策 3。留一条升级路径：若将来必须对接非 VM 后端，在同一叶子包内加一个编码器实现即可，不影响其余部分。
3. **与 ADR 0083 阶段 1 的边界。** 本决策是**单机/近期**可用的旁路出口：`app.Config` 零值（SQLite 形态）下开一个开关就能把全量指标镜像进 VM，供长期保留、Grafana、容量分析。ADR 0083 阶段 1 是**替换主存储**的路线（`tsdb.Store` 接口换 VM 实现，UI 查询走 VM）。两者不冲突：本 ADR 先行落地能给阶段 1 验证数据形状与查询负载（VM 里已有全量数据，切主存储时直接对照），阶段 1 落地后本转发器可关闭或保留为双写过渡。
4. **WAL / at-least-once（未采纳）。** 主存储在本地，转发是增益不是数据源。VM 挂一小时丢一小时转发可接受——只要计数器如实暴露 dropped。若未来有「转发不可丢」的场景（例如 VM 就是唯一长期库），那是 ADR 0083 阶段 1 主存储替换要解决的问题，不是本旁路的责任。（2026-12-02 修订：该场景已由 [ADR 0085](0085-metrics-victoriametrics-only.md) 承接；2026-12-03 该 ADR 重写为单存储形态，本旁路整体退役，可靠性升级在 `tsdbvm` 内实现。）
5. **agent 侧直发（未采纳）。** 见决策 2。1000 agent × 各一条 VM 连接的证书、限流、故障面不可取；且 agent 上送的原始样本缺 deployment 标签回填，数据质量低于汇聚点转发。
6. **每行一样本 vs 同序列合并（第一版选前者）。** 合并能省行数，但引入「序列键排序+连续性判断」复杂度；官方建议批量数千行已足够。若实测带宽成为问题（10s 一轮 × 万级样本/秒，约 1 MB/s 级），加合并优化，编码器内部改动。
7. **OTel Collector 中转（未采纳）。** VM 不支持 OTLP streaming；且 metrics 过 collector 中转增加一个组件与一跳延迟，收益仅剩「traces 已走 collector 的拓扑一致性」，不值一个常驻中间件。

## 后果

- 新增 settings key（如 `metrics_export`）与 API 三件套（GET/PUT/POST test），密文存储复用 telemetry_export 的加密通道。
- `/metrics` 新增 `aiseed_metricforward_*` 计数族；状态 API 暴露队列水位与最近错误。
- `obsingest.OnSamples` 从单消费者变双消费者：长期统计与转发器并列，回调内各自入队，互不感知。后续若再加消费者，考虑在 obsingest 内收敛为观察者列表（当前两个不值得）。
- 文档：`docs/how-to/` 增加一篇「指标转发到 VictoriaMetrics」，含 docker 起 VM、开关配置、Grafana 数据源（Prometheus 兼容指向 VM）三步。
- 本 ADR 不改 ADR 0083 的任何阶段划分；阶段 1 开工时按其原文实施，本转发器标记为「阶段 1 前的过渡能力」。
- 实施时新增架构预算项：`metricforward` 包不引第三方依赖（`go.mod` 直接依赖数不变）。

## 实施状态

已实施（2026-12-02）：`internal/server/metricforward` 包 + app 接线（`OnSamples` 挂回调、`startMetricsForward` 装配）+ settings key `metrics_forward` + API 三件套（GET/PUT/POST test）+ `/metrics` 计数族 + hermetic 测试 + 前端设置卡片与 how-to 说明，提交 `e29821c` / `80250e3`。
