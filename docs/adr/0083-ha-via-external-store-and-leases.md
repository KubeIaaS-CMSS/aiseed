# ADR 0083: 高可用走外部数据库与租约，不复活集群运行时

日期：2026-12-01 · 状态：提议中（设计稿，未实施）
关联：退役 [ADR 0080](0080-cluster-engine-behind-a-runtime-seam.md)；修订 [ADR 0074](0074-node-connection-state-from-sessions.md) 的连接权威语义；落实 [ADR 0023](0023-inference-routing.md)「为未来 HA 保留」的快照一致性、[ADR 0071](0071-installable-extensions.md) 决策 18「高可用下只在 leader 上运行插件」、[ADR 0060](0060-card-health-from-hardware-facts.md) 留下的「故障实例处置属高可用策略，另行设计」缺口；观测存储外置已由 [ADR 0085](0085-metrics-victoriametrics-only.md)（指标只有 VM）与 [ADR 0086](0086-logs-store-victorialogs-and-ui.md)（日志只有 VL）先行落地为唯一存储形态，不再是本决策阶段 1 的可选外置，原旁路转发过渡路径（ADR 0084）已退役。完整设计稿与图见 `aiseed-ha-design.md`（工作区快照）。

## 背景

控制面集群运行时（dqlite）已于 2026-11-27 整体退役（ADR 0080）：删除 `internal/server/cluster`、go-dqlite 依赖、构建标签与存根文件。退役的直接原因是构建标签污染（265 个带标签文件里只有 13 个真碰 go-dqlite），不是「集群能力不需要」——平台规模化部署后，控制面单进程仍是一个真实的故障域：进程重启期间无法创建部署、无法唤醒、无法对账，节点大面积重连还带来同步冲击。

同时，仓库里已有四处为 HA 预留的接缝，散落在各 ADR 中但从未统一：

- ADR 0023：网关选路的候选快照「为未来 HA 保留最终一致性」，亲和哈希用跨进程稳定的 FNV；
- ADR 0064：遥测的断线缓冲与补发语义（日志按序补发、序号无缺口），并留注「HA 分支上有一套进行中的实现」；
- ADR 0074：「这不是新的全局状态机或多控制面租约设计。以后连接权威改变时应更换事实提供者」；
- ADR 0071：已决定「高可用下只在 leader 上运行插件」，未实现。

ADR 0080 的教训有一条对本决策是硬约束：**能力按部署形态切换时，用运行时值注入（`cli.Options`/`app.Config`），不用构建标签**。

## 决策

**1. 目标形态：数据面 active-active，控制面 active-standby；状态外置到 MySQL（主库）与 VictoriaMetrics/VictoriaLogs（观测），agent 与既有协议零改动。**

- 不做 Active-Active 控制面：controller/reconcile 是单写者收敛语义，双写 desired state 的仲裁成本远超收益；ADR 0080 付出的代价已经证明「复制型 SQLite 塞进单二进制」在这个仓库的形态下不可维护。
- 不复活 dqlite，不引入复制型 SQLite 与数据库辅助程序：`CGO_ENABLED=0` 双静态二进制是既有交付形态，cgo 制品不再回来。
- standby 不是热备幽灵：平时承接只读 API、SSE 与 agent 会话的真实流量；切换只迁移领导权，不迁移连接。agent 的既有重连语义（会话存活逾 60 秒即重置退避、`state.sync` 全量对账、`DataHello{session_id}` 绑定）原样复用，`--server` 指向 LB/VIP（ADR 0025 的地址语义使这不成为新配置）。

**2. 接缝只取已存在的三处，不新造概念。**

- 存储：`store` 的 `RuntimeBackend` 值（runtime_backend.go）扩展 MySQL 后端；默认零值仍是单机 SQLite，`make demo` 与社区版行为不变。SQLite 特化语法（`pragma_table_info`、`json_extract`、`ON CONFLICT`）的迁移面集中在 `migrations.go`、`migration_snapshot.go`、`schema_compat.go` 与 `statsdb/write.go`，逐处改为方言适配。
- 时序与日志：`tsdb.Store` 接口（5 方法）新增 VictoriaMetrics 实现；`logstore` 的 FTS5 查询适配 VictoriaLogs 的 LogsQL 短语语义，不迁 MySQL FULLTEXT。`obsingest` 的写侧折叠（quantile、deployment label 回填）不动，新后端只收 gauge。（2026-12-03 修订：**指标与日志的存储侧已不是「阶段 1 的可选外置」，而是单机形态本身的既有外部依赖**——见 [ADR 0085](0085-metrics-victoriametrics-only.md)（指标只有 VM 一个存储）与 [ADR 0086](0086-logs-store-victorialogs-and-ui.md)（日志只有 VL 一个存储）。本条对 `tsdb`/`logstore` 后端替换的描述已由这两份 ADR 接管；**本条对 `store` 状态后端（runtime/lease）的零值承诺不受影响**。）
- 网关：`proxy` 对控制面的依赖已收敛为 `plane.Source` 与 `Tunneler`（`proxy_store_handle_refs`/`proxy_bus_hub_imports`/`proxy_adapter_refs` 三条预算钉住），网关拆为独立部署时只换装配，不换业务代码；无服务网络节点的隧道经内部 RPC 找会话持有者，复用 `server_dial` 的 HMAC purpose-tag 模式。

**3. 连接权威从进程内存改为数据库租约（落实 ADR 0074 留下的「更换事实提供者」）。**

新表 `agent_session_lease`（node_uuid 主键、server_id、session_id、ctrl/data 存活位、lease_until_ms）：hub 在既有批量上报路径 upsert 本实例持有的会话，`Online(uuid)` 改读租约缓存（进程内存 + 秒级增量同步，零热路径 SQL），函数签名与 17 个调用点零改动。租约 TTL 30 秒（约三倍心跳），覆盖「实例挂了」与「节点真的掉线」的区分。

**4. 领导权用数据库租约，单写者循环独占。**

`control_lease`（name、holder_id、expires_ms），单条原子 `UPDATE ... WHERE holder_id=? OR expires_ms<?` 抢占，TTL 10 秒、3 秒续租。`business_workers.go` 的每个 `goBG` 循环分类归属：controller、recovery（SSH 带外恢复，避免双实例 SSH 同一节点）、automation、batch（checkpoint 恢复语义不允许双跑）、agent 升级、server_dial 拨号、ops 回填归 leader 独占；`RunNodeQueues`、观测入库、健康检查各自跑。实现是 `goBG` 前包一层 `leaderOnly` 装饰器，装配层单文件改动。

**5. 跨实例事件用 MySQL 序列表，bus 本体零改动。**

`bus.Event` 是 payload-free 的（topic/key/reason，订阅者重读库），天然幂等、不保序。新表 `bus_event`（自增 seq + 三字段），`busrelay` 适配器把事务后事件批量追加、各实例秒级 poll 后在本地 `bus.PublishChange` 重放。SSE 无需粘性会话；不引入 Kafka——事件语义不需要 exactly-once，少一个有状态组件就少一个 HA 对象。

**6. 分三阶段落地，每阶段独立可上线、独立可回滚。**

- 阶段 0：网关拆 `cmd/aiseed-gateway` + 路由快照落盘 → 控制面完全宕机时 `/v1` 按快照继续服务已运行实例（推理不中断先达成）；
- 阶段 1：观测外置（VM/VictoriaLogs 后端；**此项已由 ADR 0085/0086 先行落地为唯一存储形态，单机亦依赖外部 VM/VL，不再是「配置切换、一行回滚」的可选外置**；本阶段归入 0085/0086 的实施，不再是 HA 的可回滚步骤）；
- 阶段 2：主库 MySQL + 双实例 + 租约/领导权/事件序列。验收复用 fleet 守门人（`AISEED_FLEET_NODES=200` churn 对比，HA 不得成为规模退化的借口），并加 kill-leader 场景：standby 10 秒内接管、agent 30 秒内重连完成对账。

## 取舍

- **复活集群运行时（未采纳）。** ADR 0080 关闭时已确认其成本结构：约 5500 行集群粘合、构建标签污染、企业仓库双向依赖。外部数据库路线把复制一致性问题交给 MySQL 自身，本仓库只维护接缝层。
- **etcd/Consul 做领导权与租约（未采纳）。** MySQL 已经是本方案的必备组件，租约用同一实例的表实现少引入一个有状态系统；租约的写频率（3 秒续租 × 每实例）对 MySQL 毫无压力。
- **网关仍与控制面同进程部署（保留为单机模式）。** 双进程不是唯一形态：`app.Config` 零值仍是单机单进程，HA 装配是显式选择。社区版与单机部署不受任何影响。
- **ux.db 并入 MySQL（推迟）。** 逐请求记录本就是网关本地的、可丢的观测数据，先留每实例本地；集中化的收益不抵分区与游标改造的代价。
- **评测压测 worker 归 leader（暂定）。** `benchrun` 在 server 进程内发压、与控制面共享 RSS 预算的既有约束不变；独立发压进程是后续独立项，不阻塞本决策。

## 后果

- 修订 ADR 0080 的实施状态叙述：退役后的接缝去向由本决策承接（`RuntimeBackend` 值注入的形态与 0080 决策 1 一致，只是后端从「复制型 SQLite」换成「外部 MySQL」）。
- ADR 0074 的连接权威语义按其预留更换事实提供者：`Hub.Online` 的实现改为租约缓存读取，读模型与投影规则不变。
- ADR 0071 决策 18 的「leader 上运行插件」随 `leaderOnly` 装饰器一并落实。
- CLAUDE.md 的退役集群门禁条款保留原语义（升级路径保护），措辞收敛并把「未来 HA」的指向从集群运行时改为本决策。
- CONTEXT.md 的五个集群词汇（控制面集群、成员、数据库辅助程序、传输策略、业务代际、材料证明）标记为已退役历史术语，保留释义仅用于读旧文档，新文档与代码不得使用；新增 HA 词汇（领导者、备用实例、会话租约、领导租约）在实施时补进词表。
- `store_text_columns=83` 的 opaque-snapshot 台账同时是 MySQL 迁移的列语义清单，迁移每列时引用对应条目。
- 新增架构预算（实施时）：`bare_go_launches 0`（阶段 0 顺带收敛的评审项）与 proxy 隧道 RPC 的 purpose-tag 常量表。

## 实施状态

提议中。设计稿（含目标架构图、阶段验收、~7k 行改动面估算）见同日工作区快照 `aiseed-ha-design.md`；三个阶段的代码改动不在本 ADR 范围内，各阶段开工时按 check-change-record 规则单独记录。
