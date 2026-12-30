---
title: "主库与长期统计支持 SQLite/MySQL 双后端"
status: "已接受，待实施"
created: 2026-12-30
updated: 2026-12-30
decision: "主业务库与 stats.db 支持 SQLite 和 MySQL 两种后端；SQLite 仍是默认且保持现有单机文件布局，MySQL 模式由主业务表和统计表共用一个 DSN、同一个数据库，通过不同表名区分，并使用独立连接池。MySQL 迁移采用幂等可重入和逐版本 marker 契约，不承诺 DDL 与 marker 的事务回滚。ux.db 首期继续使用本地 SQLite，VictoriaMetrics 与 VictoriaLogs 保持现有外部存储形态，不做长期双写；首期 MySQL 只支持单个 active server，控制面高可用仍由 ADR 0083 单独实施。"
rejected: "不引入 main_dsn/stats_dsn 两套连接配置，不在 SQLite 与 MySQL 之间长期双写，不把 stats.db 继续固定为不可切换的 SQLite，不把 ux.db 在本 ADR 中与主库一起迁移，不恢复 dqlite 或复制型 SQLite，不因支持 MySQL 改变默认 SQLite 部署，不让前端或业务代码分辨数据库方言，也不把 SQLite 的 DDL 回滚语义假设为 MySQL 的通用能力。"
---

# ADR 0108: 主库与长期统计支持 SQLite/MySQL 双后端

日期：2026-12-30 · 状态：已接受，待实施；本 ADR 只记录架构决策，代码尚未实现。

关联：[ADR 0055](0055-long-term-statistics.md)、[ADR 0083](0083-ha-via-external-store-and-leases.md)、[ADR 0085](0085-metrics-victoriametrics-only.md)、[ADR 0086](0086-logs-store-victorialogs-and-ui.md)、[ADR 0103](0103-tenant-identity-and-resource-governance.md)。

## 背景

当前 server 默认使用 SQLite：主业务数据位于 `aiseed.db`，长期统计位于独立的 `stats.db`，请求观测位于 `ux.db`。SQLite 适合单机、零依赖安装和开发测试，但生产部署需要把主业务数据和长期统计放到 MySQL，以便使用统一的备份、权限、运维和主备能力。

长期统计不是可随意丢弃的临时观测。按照 ADR 0055，统计数据用于 GPU 利用率、卡时、服务质量和用量分析，且与主库的租户、部署和凭证事实存在稳定关联。因此主库和 `stats.db` 需要拥有一致的后端选择和迁移契约。

`ux.db` 的职责不同：它保存高频、逐请求的网关观测记录，具备保留期限、按天清理、游标读取和可丢弃的特性。把它与主库一起迁入 MySQL 会同时引入高频写入压力、分区与游标改造、多实例写入协调以及故障降级语义，不能由“主库支持 MySQL”自然推出。

## 决策

### 1. 两种后端，SQLite 默认

主业务库和长期统计统一支持：

- `sqlite`：保持现有单机默认行为；主库使用 `aiseed.db`，统计使用 `stats.db`。
- `mysql`：主业务表和统计表使用同一个 MySQL DSN、同一个数据库，通过各自的表名区分，不建立第二个数据库连接配置。这里不把迁移用的 `Namespace`/`TablePrefix` 当作两类数据库的隔离机制。

推荐配置形状为：

```yaml
database:
  driver: sqlite
  path: ./data/aiseed.db
  dsn: ""
```

```yaml
database:
  driver: mysql
  dsn: "user:password@tcp(10.10.0.5:3306)/aiseed?parseTime=true&loc=UTC"
```

`path` 只对 SQLite 有效；`dsn` 只对 MySQL 有效。`driver`、路径和 DSN 的组合由服务端在启动时校验，不能静默回退到另一后端。零值配置仍代表 SQLite，确保现有安装、`make demo` 和离线测试不需要 MySQL。

### 2. 一个 DSN，独立连接池

MySQL 模式下，主库与 `stats.db` 共用一个 DSN 和数据库连接参数，但保持独立连接池与独立事务边界：

- 主业务表、租户表、部署表、凭证表和审计表继续由主库 store 管理；
- 长期统计表继续由 `statsdb` 管理，但使用同一 MySQL 数据库；
- 连接超时、TLS 和健康检查从同一数据库配置派生；主库和统计库分别配置最大连接数、读写用途和关闭顺序；
- 统计表不能通过独立 DSN 指向另一个数据库，以免主库事实与统计归集分裂。

代码层需要扩展或重构现有的 `store.RuntimeBackend` 打开路径，并把 `statsdb.Open(path string)` 扩展为显式的后端配置；这两个现有接缝不是现成的 MySQL 连接池。业务包、API 和 UI 不读取数据库驱动，也不根据方言分支；SQLite/MySQL 的差异集中在存储、迁移和 SQL 方言适配层。

### 3. `ux.db` 首期保持本地 SQLite

`ux.db` 在本阶段不迁入 MySQL，继续按现有网关请求记录契约运行：

- 每个 server 实例本地写入自己的请求观测库；
- 保留期限、容量上限、按天清理和游标查询语义不变；
- 迁移到 MySQL 需要单独评估分区表、索引、跨实例写入、保留清理和读侧聚合，另立 ADR 或修订 ADR 0083 后再实施；
- 本地 `ux.db` 的租户过滤和权限边界仍必须遵守 ADR 0103，不因暂缓迁移而放宽隔离。

### 4. 观测存储不变

指标继续只写 VictoriaMetrics，日志继续只写 VictoriaLogs，分别遵守 ADR 0085 和 ADR 0086。此次数据库后端切换不恢复 `metrics.db`、SQLite 日志 shadow 或双写形态，也不把 VM/VL 改成 MySQL 表。

### 5. 不做长期双写

系统不在 SQLite 和 MySQL 之间长期双写，也不以双写作为发布期间的隐式一致性方案。切换通过离线迁移、校验、备份和可恢复的停机窗口完成：校验失败时保留源库并修复或切回，不能依赖 MySQL DDL 事务回滚。迁移完成后运行时只打开一个后端，读写路径不会因为另一后端不可用而产生分叉结果。

### 6. 首期不承诺控制面高可用

MySQL 后端是单个 active server 的存储能力，不等于控制面 HA。控制面 active-standby、控制租约、agent 会话租约和跨实例事件仍由 ADR 0083 单独实施；本 ADR 不新增 leader、租约或多实例写入语义。

### 7. 与其他 ADR 的依赖

- 本 ADR 是 ADR 0083 阶段 2「主库 MySQL」的前置存储切片；ADR 0083 仍负责控制面 active-standby、租约和跨实例事件，不能从本 ADR 推导出 HA 已实现。
- 所有 MySQL 后端验收必须复用 ADR 0103 的租户隔离、平台 capability、访问原因、审计和硬配额契约；在这些契约未收口前，只能做存储层验证，不能宣布多租户商用验收完成。
- ADR 0055 的长期统计定义不变：token 用量仍在主库，其余长期统计在 `statsdb`；两个存储的事务互不争锁。
- `statsdb` 沿用 ADR 0055 决策 4 的丢失边界：进程重启允许丢失尚未写出的内存增量；网络中断、提交结果不确定和死锁重试必须依靠批次身份或等价去重边界，保证不重复计算、不静默丢失。本 ADR 不引入持久化 outbox。

## 数据库契约

### Schema 与迁移

- SQLite 和 MySQL 必须由同一套逻辑 schema 产生等价的表、列、索引、唯一约束和外键语义。
- SQLite 迁移继续在可回滚的事务内更新 schema 与 marker；MySQL 迁移不得假设 DDL 可回滚，必须按版本逐步提交 marker，所有步骤幂等、可重入，失败后修复环境并重跑不得重复创建、跳过版本或误判已完成。重启必须从最后一个已确认 marker 继续。
- SQLite 专用语法、占位符、布尔/时间类型、`ON CONFLICT`、索引表达式和 JSON 查询必须集中适配；业务层不得散落方言判断。
- MySQL 适配必须显式处理当前 SQLite-only 语句，包括 `PRAGMA user_version`、`INSERT OR REPLACE`、`INSERT OR IGNORE`、`ON CONFLICT ... RETURNING` 以及 `sqlite_master`/`pragma_table_info` 等 schema 查询；`statsdb` 在 MySQL 下使用具名版本表而不是 `PRAGMA user_version`；不得以驱动名判断后继续执行 SQLite SQL。
- 现有 SQLite 数据迁移到 MySQL 必须是显式离线命令或受控运维流程，先校验源库版本、目标库为空/匹配版本、行数、主键、唯一键、租户归属和审计摘要，再切换服务。
- 迁移失败不得删除或覆盖源 SQLite 文件；目标库未通过校验不得被标记为可启动生产库。

### 事务与并发

- 主库写入、租户隔离、硬配额预留/释放和审计继续由现有 store 事务边界保证。
- `statsdb` 的增量累加必须在 MySQL 下保持单写者、幂等和失败重试语义，不把统计更新改成全表回扫。阶段 3 必须定义批次身份或等价的去重边界，处理提交不确定、死锁重试和进程重启，不能因为整事务重试而重复累加；单进程单写者不等于天然幂等。
- MySQL 的隔离级别、锁等待和死锁错误必须映射为稳定的存储错误；可重试事务只能在已有幂等边界内重试，不能重复发布事件或重复释放配额。
- 连接池耗尽、网络中断、事务回滚和主库重启必须可观测，并在请求/API 层返回与 SQLite 等价的错误类别。

### 多租户隔离

- 主库和 `stats.db` 的查询、写入、迁移校验都必须保留 `tenant_id` 约束及 ADR 0103 的平台特权边界。
- MySQL 共享数据库不等于共享租户视图；普通请求不得通过表名、ID、统计聚合或导出接口读取其他租户。
- 迁移工具必须校验租户归属一致性，发现缺失、重复或跨租户外键时停止迁移，不自动猜测默认租户。

### 配置与离线命令

- `server.yaml` 增加严格校验的顶层 `database` 段，字段固定为 `driver`、SQLite 的 `path` 和 MySQL 的 `dsn`。整个 `database` 段省略时等价于 `driver: sqlite`，沿用 `data_dir` 派生路径；段一旦出现，就按 `driver` 严格校验必填字段、互斥字段和未知字段，不能静默回退到另一后端。
- SQLite 模式下，数据库路径优先级固定为 `--db` > `database.path` > `<data_dir>/aiseed.db`。`database.path` 若提供，按 `data_dir` 相对路径解析并必须落在 `data_dir` 内；`master.key`、`stats.db` 和 `ux.db` 始终以 `data_dir` 为根，不随主库路径迁移。
- `serve`、`migrate`、`reset-password`、`support-bundle`/离线诊断和安装/升级流程必须从同一份配置解析数据库后端。现有 `--db` 继续表示 SQLite 文件路径以保持兼容；MySQL 模式下 `--db` 必须报命令级错误，所有离线命令统一使用 `database` 段已解析的 DSN，不得静默把 DSN 当文件或把本地 `aiseed.db` 当后端。
- `stats.db` 在 SQLite 模式仍由 `data_dir/stats.db` 打开；MySQL 模式不创建或读取本地 `stats.db`，而是使用同一 DSN 下的统计表。
- MySQL DSN 的主机可以使用可解析的 DNS 名称或 IP 字面量；示例优先使用部署现场可达的 IP，但不把 DNS 禁为架构限制。DSN、`server.yaml` 和本地 `master.key` 都属于部署敏感材料。安装与升级必须保持配置文件 owner-only 权限，日志、API、诊断包和 UI 不得回显 DSN 密码；备份 MySQL 数据时必须同时备份并保护 `master.key`，否则主库中的加密凭据无法恢复。

## 被拒方案

- **两个 DSN（`main_dsn` 与 `stats_dsn`）：** 允许主库与统计库漂移到不同实例，增加配置矩阵、备份一致性和故障定位成本；本阶段选择一个 DSN。
- **只把主库迁入 MySQL，`stats.db` 永久固定 SQLite：** 统计仍受单机文件、备份和接管限制，无法满足统一生产运维；本阶段让两者共享后端选择。
- **把 `stats.db` 和 `ux.db` 一起迁移：** 两者写入特征和保留语义不同，会把高频观测改造风险混入主库迁移；`ux.db` 另行决策。
- **SQLite/MySQL 长期双写：** 需要冲突解决、顺序、重试和读源切换，复杂度大于本阶段收益，且容易形成双份不一致事实。
- **恢复 dqlite 或复制型 SQLite：** 与 ADR 0080 的退役结论和 ADR 0083 的外部数据库方向冲突。
- **让业务层根据驱动名分支：** 会复制 SQL 语义并破坏可测试性；差异必须留在后端与迁移适配层。

## 实施阶段

1. **后端接缝与配置：** 扩展或重构 `RuntimeBackend`、`statsdb` 打开接口和 `app.Config`，接入 MySQL 驱动，增加严格的 `server.yaml` `database` 段、单 DSN 校验、独立连接池和命令级错误；SQLite 保持兼容。
2. **schema 与迁移：** 为主库和统计表建立 MySQL 方言迁移，补齐版本 marker、幂等、失败重入、重启恢复和旧 SQLite 只读校验。MySQL 不把 DDL 回滚作为前提，逐版本完成并确认 marker 后再进入下一版本。
3. **存储契约：** 逐包替换方言散落点，显式改写 `ON CONFLICT`、`INSERT OR REPLACE`、`INSERT OR IGNORE`、`RETURNING`、`PRAGMA` 和 SQLite schema 查询，逐列对齐 ADR 0083 指定的 `store_text_columns=83` 台账，处理 MySQL `utf8mb4` 索引长度与 SQLite `TEXT`/`gorm:"size:"` 的等价性，确保事务、唯一键、时间精度、分页游标、配额和租户过滤在两种后端等价；`statsdb` 交付批次去重和提交不确定恢复语义。
4. **离线迁移工具：** 实现 SQLite 到 MySQL 的停机迁移、校验报告、失败保留源库和显式切换流程；不做运行时双写。
5. **定向与完整验收：** 先跑双后端存储/API 契约，再跑迁移失败重入、重启恢复、多租户负例、并发配额、统计增量和故障恢复；最终按仓库测试规约执行完整门禁。`ux.db`、VM/VL 和 HA 不纳入本阶段的通过条件。

## 验收要求

- 默认 SQLite 的现有启动、迁移、备份恢复和离线测试全部保持通过。
- MySQL 空库初始化、重复启动、schema marker、迁移失败后的修复重入和重启恢复通过；不把 MySQL DDL 回滚写成通过条件。
- 主库与 `stats.db` 使用同一个 DSN、各自独立连接池和独立事务边界，能够独立读写各自表；错误配置被启动期拒绝，SQLite 模式不创建 MySQL 连接。
- SQLite 与 MySQL 的 API 契约、分页、排序、时间精度、唯一约束、可回滚业务事务和错误码一致；迁移 DDL 使用各自的失败恢复契约。
- 双租户创建、读取、修改、删除、统计查询、审计和导出均有跨租户负例；平台管理员路径仍需显式 capability、访问原因和审计。
- 配额预留、失败释放、取消、超时、重启恢复和并发 upsert 在 MySQL 下不超发、不重复释放。
- `statsdb` 增量累加在连接中断、提交结果不确定和死锁重试后保持可对账，不能把失败增量静默丢失或重复计算；进程重启允许丢失尚未写出的内存增量（ADR 0055），验收必须证明批次去重边界和该丢失边界不会被扩大。
- SQLite 到 MySQL 离线迁移前后行数、主键、唯一键、租户归属、审计摘要和统计汇总一致；失败时源 SQLite 不变。
- MySQL `utf8mb4` 索引长度、SQLite `TEXT` 与 `gorm:"size:"` 列约束、排序和唯一键行为等价；`store_text_columns=83` 台账中的每一列都有迁移证据。
- 明确记录未验收项：`ux.db` MySQL 化、控制面 HA、跨实例请求观测集中化，以及任何真实云厂商依赖。

## 后果

SQLite 继续提供零依赖的默认安装和本地开发体验；生产用户可以把主业务数据与长期统计集中到一个 MySQL 数据库，统一备份和运维。代价是需要维护 MySQL 驱动、方言、独立连接池、逐版本迁移、离线命令和迁移校验工具，并为 SQLite/MySQL 建立同一套契约测试。部署备份必须同时保护数据库内容、DSN 配置和 `master.key`。`ux.db` 暂缓迁移保留了高频请求观测的本地隔离和现有保留策略，但多实例下的集中请求查询仍是后续独立工作。
