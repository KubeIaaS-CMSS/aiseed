# ADR 0085: 监控读路径数据源开关，单机形态不依赖外部时序库

日期：2026-12-02 · 状态：提议中（设计稿，未实施）
关联：修订 [ADR 0084](0084-metrics-sidecar-forward-to-victoriametrics.md) 的「主存储不动」边界与转发范围；消费 [ADR 0084](0084-metrics-sidecar-forward-to-victoriametrics.md) 建立的转发器骨架与设置三件套；落实 [ADR 0083](0083-ha-via-external-store-and-leases.md) 点名 `tsdb.Store` 接缝的注入原则——「零值仍是单机 SQLite」；与 0083 阶段 1（观测外置）的路线关系见决策 6。

## 背景

控制台的监控读路径（`monitor` / `monitorapi` / `experience_history` / `pdverify`，约 40 个 API 面上的指标名）当前全部走 `tsdb.Store` 接口读 `metrics.db`。接口本身就是为此预留的：包注释原文写明「Store interface isolates the storage backend so a Prometheus or VictoriaMetrics implementation can replace the SQLite one later **without touching callers**」，全部调用方已核实以 `tsdb.Store` 为参数注入（`monitor/inputs.go:115` 的 `TSDB tsdb.Store` 等），换实现不动读路径代码。

ADR 0084 落地的转发器把指标旁路镜像进 VM，当前 VM 里已有节点/网关/peer 序列在持续写入。但两个事实阻碍「控制台直接读 VM」：

1. **镜像不完整**：`onSamples` 钩子挂在 `obsingest/metrics.go:126`，位于 `applyQuantiles` **之前**——转发出去的是原始 `_bucket` 样本，而监控页的延迟图读的是 SQLite 里折好的 `quantile=0.5/0.95/0.99` gauge（`monitor/overview_service.go:291-305` 的 `filterQuantile`）。VM 缺监控页要读的分位数序列。
2. **部署形态差异**：单机形态零外部依赖（`app.Config` 零值 = SQLite）是 ADR 0083 对升级路径的承诺；但 HA 形态（0083 阶段 1）需要观测外置到 VM 以拿长保留期与标准查询面。两种形态需要的是同一个接缝的不同取值，不是两套读路径。

## 决策

**1. 读路径数据源由 `app.Config` 单一枚举决定，零值是 SQLite（现状），不做 per-request 切换。**

枚举三态：

- `sqlite`（零值，默认）：现状，读 `metrics.db`，零外部依赖；
- `vm`：读 VM（`tsdbvm` 读适配器），监控页窗口可超 72h，保留期归 VM；
- `shadow`：真值仍读 SQLite，同时查询 VM 并对比打日志——投产 `vm` 形态前的浸泡期形态。

配置经 `server.yaml` 进 `app.Config`（ADR 0083 的运行时值注入原则，不用构建标签），启动装配时生效、**不热切换**：数据源属部署形态，运行中翻转会让监控读的口径与缓存漂移。开关在装配层收口（app 组合根构造 `tsdb.Store` 注入值的一个工厂函数），**不进 API 层、不做 `?source=vm` 参数**：per-request 双语义会污染监控页缓存与统计口径，且违反「前端不做业务判断」（数据源是部署形态决策，不是用户偏好）。UI 只做只读显示：监控页一个数据源徽标（SQLite / VM / Shadow）与 VM 不可达时的降级提示，状态由 server 下发，不做切换按钮。

**2. 补全镜像：`obsingest` 增加折叠后钩子，VM 收到与 `metrics.db` 相同形状的样本。**

`writeMetricsBatch`（`obsingest/metrics.go:126-128`）在 `onSamples`（原始批次）与 `tsdb.WriteBatch(applyQuantiles(batch))` 两步之间没有可挂回调的点。改造为：`applyQuantiles` 的输出同时喂 `tsdb.WriteBatch` 与新钩子 `onQuantileSamples`（原始 `_bucket` 继续走既有 `onSamples`，两条都转发，外部工具可 `histogram_quantile` 算任意分位，控制台读折叠 gauge——增量约每 family 3 条 gauge，可忽略）。VM 转为读存储后，「转发内容 = 读路径需要的内容」成为可测试的契约。

**3. 新叶子包 `internal/server/tsdbvm`：实现 `tsdb.Store` 的读侧；`vm` 形态注入的是组合实现（写 SQLite、读 VM）。**

- `QueryRange` → VM `/api/v1/query_range`：`matchers` 映射为 MetricsQL 标签相等选择器，step 语义同为「每桶取最后值」；
- `QueryLatest` → `query_range` 加宽窗口取尾点，**不用 instant query**——VM 默认 `-search.latencyOffset=30s` 会把刚导入的样本判为未成熟，instant query 返回空（本仓库实测踩过的坑）；
- `Retain` → no-op，保留期交给 VM 的 `-retentionPeriod`；
- `Close` → no-op；
- HTTP 经 `outbound.SafeTransport`（SSRF 校验），端点与鉴权复用 0084 的 settings 存储。

`vm` 形态下注入读路径的 Store 是组合实现：`WriteBatch` 仍写 SQLite（回退保障与 0083 阶段 1 终局前写侧不迁），`QueryRange`/`QueryLatest` 走 `tsdbvm`，`Retain` no-op。组合体放 `tsdbvm` 包内（`combined`），app 工厂只选注入谁，不自己拼。

**4. 双实现的正确性由同一套契约测试守护。**

`tsdb` 包现有语义测试（bucketing 取尾值、空结果 marshaling 为空数组、seek 与 scan 一致等）抽成共享用例，`tsdbvm` 用真 VM 容器（docker，CI 同 `l2` 标签）跑同一套断言。SQLite 读路径在 VM 形态转正后进入只修不加的冻结态。

**5. 转发器可靠性升级仅随 `vm` 形态发生。**

`sqlite`/`shadow` 形态下，0084 的有界队列 + 丢批计数是正确语义（主数据在本地）。`vm` 形态下 VM 成为主存储，转发器改为磁盘 spool + 阻塞/重试 + UI 可见的降级状态；单机默认形态不背这套复杂度。

**6. 与 ADR 0083 阶段 1 的关系：本决策是其观测外置工作流的先行实施。**

0083 阶段 1 原文要求「观测外置 VM/VictoriaLogs，经 `tsdb.Store` 既有接缝值注入」。本决策把该工作流的**读侧**提前做实并验证（`sqlite→shadow→vm` 浸泡），阶段 1 开工时观测外置已消化完毕，不再与状态外置（MySQL 租约）挤在同一批改动里。HA 部署的最终形态就是本决策的 `vm` 形态，无第二套机制；代码零值默认始终是 `sqlite`，单机升级路径零变化（0083 对零值的承诺不因本决策动摇）。

## 取舍

1. **全量切 VM vs 开关（选开关）。** 一次大爆炸切换让所有单机用户同时继承 VM 网络依赖，出问题只能回滚发版；开关把切换风险变成配置翻转，shadow 形态提供生产浸泡与双读对比。开关成本约 0.5~1 人日，消掉的是不可逆切换这一最大单一风险。
2. **`?source=vm` per-request 参数（未采纳）。** 每条读路径双语义污染缓存与口径；数据源属部署形态，归装配层。
3. **控制台读折叠 gauge vs VM 现算分位数（选折叠 gauge）。** 监控页语义（p50/p95/p99 三条线）与 SQLite 形态完全一致，shadow 对比零口径差；`histogram_quantile` 现算留给外部工具（Grafana）用原始 `_bucket`，两边数据都在（决策 2）。
4. **`Retain` 真删 vs no-op（选 no-op）。** 读侧适配器对数据生命周期没有责任；VM 形态下保留期是 VM 部署参数，`data_retention.yaml` 的 `metrics` 段随 `vm` 形态移除。
5. **写侧直写 VM vs 组合 Store（选组合）。** 过渡期写仍进 SQLite（`shadow` 需要 SQLite 真值做对比；从 `vm` 回退 `sqlite` 也依赖它），`tsdbvm` 只实现读。写侧直写 VM 属于 0083 阶段 1 完成后的终局，不提前。

## 后果

- 修订 ADR 0084 决策 1 的边界：旁路定位在 `sqlite`/`shadow` 形态下不变；`vm` 形态下转发器升格为主存储写入器，可靠性模型随之升级（决策 5）。
- 新增 `server.yaml` 配置项（数据源枚举）与一个状态字段（供 UI 徽标）；settings 表不加新 key——数据源是部署形态，不进运行时热切换配置；监控 API 响应不变形状。
- `obsingest` 新增 `onQuantileSamples` 钩子：第三个消费者进同一回调位，与 opsstats、metricforward 并列。
- 新架构预算项（实施时登记）：`tsdbvm` 包不引第三方依赖（`go.mod` 直接依赖数不变）。
- 监控页窗口上限检查：`vm` 形态下各监控 API 的 `sinceMS` 截断放开到 VM 保留期，需逐端点核对（`monitor` 各窗口常量）。
- `logs.db` 与 `ux.db` 不在本决策范围：日志与请求记录不走 `onSamples`，保留 SQLite 形态。
- 实施分四阶段（补全镜像 → shadow 浸泡 → `vm` 形态投产 → 砍 metrics.db），各阶段可独立回滚；实施计划见 `docs/dev/metrics-read-source-plan.md`，代码改动按 check-change-record 规则单独记 change-record。

## 实施状态

提议中。读路径调用方清单、指标名清单（~40 个）、分阶段实施计划与各阶段验收标准见 `docs/dev/metrics-read-source-plan.md`。
