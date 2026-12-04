# ADR 0086: 日志存储替换为 VictoriaLogs，查询界面按新能力重做

日期：2026-12-02 · 状态：已接受（已实施；`logstore` 的 SQLite 实现冻结保留，仅供迁移命令与测试）
关联：与 [ADR 0085](0085-metrics-victoriametrics-only.md) **同构**（2026-12-03 起 0085 亦为单存储直切，两侧共同确立「观测存储只有一个后端」的心智模型；早期 0085 的三态开关草案已放弃）；复用 [ADR 0084](0084-metrics-sidecar-forward-to-victoriametrics.md) 的设置三件套与 `outbound.SafeTransport` 骨架；落实 [ADR 0083](0083-ha-via-external-store-and-leases.md) 阶段 1 的 VictoriaLogs 部分（0083 原文点名 `logstore` 的 FTS5 查询「适配 VictoriaLogs 的 LogsQL 短语语义」）；前端行为遵守「前端不做业务判断」（CLAUDE.md，聚合与口径归 server）。

## 背景

`logs.db` 是自研 SQLite 日志库（`internal/server/logstore`，约 1200 行）：按 UTC 天分区 + 外部内容 FTS5 + 触发器同步 + 整分区 DROP 保留。它对单机「平台自身看盘」是够的，但与旧指标库是同一组困境：保留期受单文件 SQLite 约束、无标准查询面（外部系统接不了）、HA 形态下（0083 阶段 1）多实例不能共享一个日志库。指标侧最终没有走「旁路镜像 → 读侧开关」的过渡形态，而是直接收敛为「VM 是唯一存储」（ADR 0085）；日志按同一心智模型收敛为「VL 是唯一存储」，团队目标始终是：**日志存储最终替换为 VictoriaLogs**。

技术前提已于 2026-12-02 实测验证（本地起 v1.55.0 容器、灌入 47 条贴近 aiseed 形态的样本）：

- **写入**：`/insert/jsonline`，`logstore.Entry` 六字段中 `instance`/`node`/`level`/`source` **平铺为独立字段**（非 `_stream`——实测 `_stream` 的 `{k=v}` 格式解析极严，无引号整条静默丢弃，且 stream 基数不可控），`TimeMS` 转 ISO8601 写 `_time`，`Line` 写 `_msg`；
- **查询**：LogsQL 与 FTS5 布尔语法**结构同构**（词/短语/AND/OR/NOT/括号/前缀 `*`），转换器原型 105 行已通过含 UI 实际生成形态（`(timeout) AND ("out of memory" OR "no such container")`）的全部用例；
- **聚合**：`/select/logsql/hits?step=1m&field=level` 与 `* | stats by (instance) count() as n` 直接覆盖 `Histogram` 与全局分组——这两项是现在 UI 做不到的（现在只能看当前页 500 行）；
- **语义差异**（必须显式处理）：VL 的 `end` 是排他 `[start, end)` 而 `Filter.ToMS` 含含；VL 无 rowid，`Context` 的精确 `(ts, id)` 锚点不可移植。

## 决策

**1. 日志只有一个存储：VictoriaLogs。没有 SQLite 日志形态，没有 shadow 对比形态，没有组合 Store。**

与 0085 **同为单存储直切，没有形态差异**：两侧都只有一个存储、没有开关、没有回退、没有 shadow，共同确立「观测存储只有一个后端」的心智模型。日志侧细化理由与指标侧不同，但结论一致——指标侧放弃三态是因为双形态成本（双读对比、组合 Store、三态枚举）高于「单机不依赖 VM」的价值；日志侧则根本不存在可用的过渡形态：`Context` 的 rowid 锚点、FTS5 与 LogsQL 的分词差异、日志页的游标分页语义，都意味着双写两侧的答案**永远不会完全一致**，shadow 对比会产生无穷尽的伪差异告警，组合 Store 则让每条读路径都背着「哪个才是真值」的问题。既然过渡形态是伪命题，日志的替换就是**一次性切换**：端点配置落在 0084 的 settings 三件套里（`logs_storage` 行，端点与加密的鉴权 header），通过「设置 → 集成 → 日志存储」卡片保存后热切换（`Configure` 同时唤醒 spool 重放循环，修复的端点立即排空积压）；`server.yaml` 的 `logs_victorialogs_url` 只是部署默认值，settings 行优先。两处都无端点即启动失败并明示需要配置——日志没有「零值降级到本地」的合法形态。切换前的正确性由契约测试承担（决策 2），不靠线上双读兜底。

**2. 新叶子包 `internal/server/logsvl`：完整实现 `logstore.Store`（读与写，VL 是唯一存储）+ FTS5→LogsQL 转换器；现有 `logstore_test.go` 的 37 个用例抽成共享契约测试。**

- `Append` → `/insert/jsonline`：平铺字段 JSON line，一次请求一批（实测 500ms 内可查回，契约测试轮询验证）；可重试失败按 1s/2s/4s 退避，仍失败则整批落到 `<data>/log-spool` 有界磁盘暂存（默认 2 GiB），后台循环补发，只有暂存满或永久拒绝（非 429 的 4xx）才丢批并计数——VL 是唯一存储，暂存是丢数据保护而非镜像保护，写入不因 VL 不可达而阻塞摄取（`obsingest` 的有界队列与丢弃计数，ADR 0064，仍承接过载语义）；与 ADR 0085 decision 5 的指标 spool 同构；
- `Search` → `/select/logsql/query`：转换器先把 `Filter.Query` 的 FTS5 语法翻成 LogsQL（词→带引号词、`col:value`→`value`、`token*`→`"token"*`，转换器独立成文件自带表驱动测试）；`Filter.Instance` 前缀语义用 `instance:"<uuid>"`，`Instances` 集合用 `instance:in(...)`，`Level` 的 ≥ 语义用 `level:in(warn,error,fatal)`；`end` 参数做 `+1ms` 转排他；
- `Tail` → `Search` 倒序取 limit 再反转，同现状实现；
- `Histogram` → `/select/logsql/hits?step=<bucketMS>&field=level`，返回结构实测与现有 `Bucket{StartMS, Counts[level]}` 几乎一一对应，仅差零桶补齐（`addMissingZeroHits` VL 已做）与空 `level` 字段并入 other 的归并——归并放转换层；
- `Context` → **接受降级**：以锚点 `_time` 为中心取 `±N` 窗口再按内容匹配定位（`matchIndex` 尽力而为，同毫秒同文本不可区分时报告 -1 语义不变）。契约测试对 Context 放宽该用例的排序断言，其余 36 个用例全量保留；
- `Retain`/`Checkpoint` → no-op（保留期是 VL 的 `-retentionPeriod`），调用方已核实不依赖其返回值语义；
- HTTP 经 `outbound.SafeTransport`，端点配置复用 0084 settings 存储。包不引第三方依赖（`encoding/json` + stdlib）。

**3. 查询界面按 VL 新能力重做，三个设计决策如下（与其他规约冲突时以本决策为准）：**

**3a. 全局分组统计做成顶部常驻卡片 + 分组视图二选一？——做「视图切换」，不做常驻卡片。**

理由：常驻卡片每次搜索都多一次聚合查询，日志页高频自动刷新（30s 轮询）下放大读压力；而 vmui 的 Group 视图已被验证是「需要时才发生」的正确交互。落地形态：视图切换器（列表 / 表格 / 分组 / JSON），分组视图按 `instance`/`level`/`node`/`source` 维度切换，组头显示计数与级别徽标，计数来自后端 `stats by` 聚合而非前端对当前页计数（遵守「前端不做业务判断」：聚合口径归 server，前端只渲染）。

**3b. 查询语法暴露（语法提示、行内点选筛选）给终端用户？——不做语法编辑器，保留快捷标签 + 输入框透传，新增「字段点选筛选」。**

理由： LogsQL 语法的受众是运维，平台终端用户已有快捷标签（Traceback/OOM 等）覆盖 90% 场景；vmui 的查询编辑器（语法高亮、自动补全）依赖其整套 state 上下文，移植成本高且与 antd 风格割裂。但**行内字段点选**（点实例 ID/级别/节点加筛选，vmui 的 `FieldFilterInclude` 模式）保留——它不暴露语法，是点选交互，且 VL 平铺字段后天然支持。语法转换器（决策 2）的存在保证输入框的 FTS5 习惯用法（`AND`/`OR`/引号/`*`）继续有效，用户无感。

**3c. 时间列与行密度：默认紧凑。**

理由：日志页是排查工具，密度优先；VL 返回毫秒精度（`10:00:01.332`），秒级显示丢信息。落地形态：时间列默认只显示 `HH:mm:ss.SSS`（跨天自动加日期前缀），整行放开 `nowrap` 改 `break-all` 长行换行（当前 `whiteSpace: nowrap` 迫使横向滚动），提供「舒适」档开关记忆到 localStorage。同时移植 vmui 的 `ansiParser`（187 行，改 import 即用）与 `logLevel` 推断（74 行）——ANSI 处理在当前代码中为 0 处，vLLM/SGLang 的彩色输出现在是乱码，这是体感最强的一处。

**3d. 默认来源与时间窗口：默认看全部来源，预设窗口每次查询重新计算。**

理由：接口不指定 `source` 时默认 `instance` 是 SQLite 时代的兼容口径（实例日志是主内容，server 自身日志噪音大），但 VL 里只有一种日志流，控制台若沿用该默认，在没有容器运行时打开日志页就是一片空白——而 vmui 的 live tailing 同时能看到几百条 server 行，两边对不上会被当成页面坏了。落地形态：前端显式带 `source=`（全部），来源选择器负责收窄；接口默认值不动（有文档与外部调用方依赖）。时间窗口同理：原本预设范围的 `from` 在挂载时用 `Date.now()` 算一次后冻结，`30m` 预设会随时间悄悄变成「打开页面以来的全部」，与逐秒刷新的 tail 视图口径不一致；改为每次查询用 `range` 现算，`runSearch` 的身份仍只依赖 `range`/`absoluteWindow`（不含时钟），不会触发重渲染循环。

**4. 前端其余改动遵循既有规约：** 级别配色用平台 design token（`--color-text-danger` 等）不用 vmui 的硬编码色；视图切换用 antd 组件实现不引 Preact；`LogsHistogram` 从 2 色扩 5 色（`hits?field=level` 直接给每级计数）；traceback 折叠、上下文窗口、CSV 导出、i18n 全部保留现状行为。

## 取舍

1. **三态开关 vs 单存储直切（选直切，与 0085 同构）。** 指标侧早期曾选三态（shadow 对数值序列可精确对比），但已放弃（见 0085 背景三条反馈）；日志的双读对比在 rowid 锚点与分词差异下永远伪差异，组合 Store 制造双真值问题，连过渡形态都不成立。两侧最终都收敛为单存储直切。单机用户的网络依赖由部署文档承担（VL 与 server 同机部署是推荐形态），不由代码形态承担。切换风险由契约测试 + 切换前的一次性数据迁移命令（取舍 5）承接。
2. **vmui 整体嵌入 vs 借鉴重做（选重做）。** vmui 的 `getDefaultServer()` 虽支持反代嵌入，但其鉴权是全局单账号 basic auth（无角色概念，与平台 `managementAuth` 冲突）、术语体系（`_stream`/`_msg`）对终端用户是负担、且 Preact 组件栈与 React 19 + antd 不兼容。借其交互模式（分组视图、ANSI、字段点选），不借其代码栈。
3. **`Context` 精确锚点 vs 时间窗口降级（选降级）。** VL 无 rowid 是硬约束；上下文窗口的用途（看错误前发生了什么）对同毫秒排序不敏感，且 `matchIndex=-1` 的缺失语义已有契约（`logstore.go:305-312` 注释）。SQLite 仅作为契约测试的语义参照实现保留，不进主装配。窗口圈定从「实例 → 节点」扩为「实例 → 节点 → 来源」三级（2026-12-04 修复：server 自身日志两者皆无，旧约束使每一条 server 行的上下文点击都 400 且前端吞错，表现为按钮点了没反应）；VL 侧取窗改两段查询（`[ts-span, ts]` 用原生 desc 取 before、`[ts, ts+span]` 用 `sort by (_time) asc` 管道取 after），单次全 span 降序 + limit 会拿到窗口内最新 N 行而非锚点邻行，嘈杂来源下锚点根本不在返回里；不能用 `sort_direction=asc`——该参数至今是 VL 的 open feature request（issue #924），至少到 v1.33 都被静默忽略。读取失败由前端在上下文位置内联提示。
4. **日志写入直推 VL（agent → VL）vs server 汇聚（选 server，同 0084 决策 2）。** agent 只有一条到 server 的出站连接是安全基点；`obsingest` 的批量/反压/丢批计数链路复用，agent 零改动。
5. **迁移存量 `logs.db` 数据 vs 从切换日起只写 VL（选后者，另提供可选迁移工具）。** VL 保留期本身以天计，历史日志价值密度低；切换后**只写 VL，不存在双存储**。迁移工具（SQLite 读 → jsonline 写）约 80 行，作为可选命令提供不默认执行，其 SQLite 读端仅供该命令与契约测试使用，不进主装配。

## 后果

- `logstore` 包新增 `logsvl` 兄弟叶子包；装配层注入 `logsvl`，`logstore.OpenSQLite` 仅供迁移命令（取舍 5）与测试使用，不进主装配。
- server 自身日志（`selflog` → `RunSelfLogs` → `source=server` 行）的入库级别由 `log.store_level`（`--log-store-level`）控制，默认 `info`（调试期可直接搜到自身运行记录），可取 `debug`/`warn`/`error`/`off`；与 `log.level`（文件与 stderr）相互独立，生产降本可设 `warn`，`off` 完全关闭入库。此前硬编码 `Warn` 导致默认只能看到稀疏告警，调试不便。
- 新增 `logs_storage` 设置行（VL 端点与加密鉴权 header，复用 0084 settings 存储）与「设置 → 集成 → 日志存储」卡片，保存即热切换并显示写入状态徽章（正常/本地缓冲/设置无法应用）；`server.yaml` 的 `logs_victorialogs_url` 仅作部署默认值。无数据源枚举、无数据源切换徽标——日志只有一种形态。
- `logstore_test.go` 的用例抽为 `storetest` 共享包：SQLite 与 VL 两实现跑同一套断言（Context 用例放宽排序，其余全量）——与 0085 决策 4 的契约测试模式一致。
- 现有 UI 行为不破坏：traceback 折叠、上下文、CSV、快捷标签、自动刷新全部保留；新增视图切换、分组统计、ANSI、多色直方图、字段点选。
- 新架构预算项（实施时登记）：`logsvl` 包不引第三方依赖；`logs.db` 形态进入只修不加的冻结态（同 0085 对 metrics.db 的安排，时点在 `vlogs` 形态转正后）。
- 与 0083 阶段 1 的关系：本决策完成 0083 阶段 1 的 VictoriaLogs 部分；日志侧无形态枚举，HA 与单机是同一个 `logsvl`。
- 实施顺序：① `logsvl`（读写完整，已落地）→ ② 装配接线 + 存量迁移命令 → ③ 前端四视图/分组/ANSI → ④ 日志存储设置卡片 + spool + 热切换 → ⑤ `logstore` 的 SQLite 实现冻结保留给迁移命令与契约测试，不进主装配（不删除，语义参照与迁移工具仍需要）。①—④已落地。

## 实施状态

已实施（未提交）。`logsvl` 读写与 9 项契约测试、FTS5→LogsQL 转换器、前端四视图/分组/ANSI/多色直方图、日志存储设置卡片与磁盘 spool 均已落地；实测记录（容器验证、6 项查询模式、4 个坑）与前端六项优化的逐项评估见本次会话工作区快照。剩余：`logstore` 的 SQLite 实现按取舍 5 冻结保留给迁移命令与测试，不进主装配。
