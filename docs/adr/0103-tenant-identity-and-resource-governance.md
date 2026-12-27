---
title: "租户、账号与资源治理的独立实施边界"
status: "实施中（首期尚未完成验收）"
created: 2026-12-12
updated: 2026-12-28
decision: "第 9 项按本 ADR 分阶段实施；首期采用空数据目录全新安装，不支持旧单租户版本原地升级、历史资源归属回填或旧凭证兼容；节点重新纳管，推理服务及租户资源重新创建。后续仍以租户作为数据归属、账号管理与隔离边界；账号模型支持多租户 membership，但首期默认单租户；首期只做本地账号、租户切换、角色权限、资源隔离、租户级硬配额与审计，OIDC、项目层级、计费和审批超额另行设计。普通凭证单租户绑定，平台管理员跨租户访问使用独立平台能力、专用接口、访问原因和审计；平台能力由有效管理员登录会话显式申请，最长五分钟，绑定会话、操作者、active tenant、membership version、目标租户、动作和原因，不能作为登录凭证，普通平台 token 不可申请或使用。"
rejected: "只加 tenant_id 而不改全部读写会形成假隔离；提前将组织体系混入 1–8 会扩大迁移与授权风险；照搬尚未实现的上游设计不能构成功能承诺；拒绝为旧部署、节点和凭证保留隐式默认租户、自动授权或读写兜底。"
---

# ADR 0103: 租户、账号与资源治理的独立实施边界

日期：2026-12-12（2026-12-28 更新） · 状态：实施中（首期尚未完成验收）

## 授权与状态

用户已要求制定第 9 项的 ADR，并逐条确认了本文件的设计选择。用户已授权按本文件开始编码。身份、核心资源 scope、grant、配额及审计已有部分工作区实现，首期尚未完成验收，不能把数据结构或定向测试等同于整项能力已经交付。

本决策细化 ADR 0089 的按实际需求扩展边界。2026-12-22 用户进一步明确：无需支持老版本升级及旧推理服务、已纳管节点等历史资源的特殊处理，以下全新安装边界取代此前的历史迁移与兼容窗口要求。

## 全新安装交付边界（2026-12-22 修订）

- 多租户版本使用空数据目录和新数据库初始化；旧推理服务、模型记录、纳管节点、会话、API key、平台 token、助手配置、任务和观测索引不自动迁入。
- 节点按新平台的注册流程重新纳管；租户通过显式 grant 获得节点/GPU 访问范围。默认租户仅是初始化入口，不天然拥有全部新节点，也不获得 `terminal` 或平台管理能力。
- 推理服务和其他业务资源在新平台按所属租户重新创建，凭证重新签发。缺少租户上下文或 owner 的业务读写直接拒绝，不补默认租户，不按用户名、旧资源 ID 或旧请求猜测归属。
- 不交付历史归属回填、隔离区恢复工具、旧 ID 映射、旧 session/JWT 或旧客户端的兼容窗口。未来若需要数据导入，须独立设计和验收。
- 保留数据库 schema 版本管理、新版本自己的初始化/演进迁移、事务、幂等、启动失败恢复和备份恢复约束。恢复只适用于匹配多租户版本的数据，不承诺旧二进制打开新数据库。
- 安装/启动必须拒绝不支持的旧数据目录并给出明确错误，不能自动清空、静默归属默认租户或在旧部署旁直接启动未隔离的数据面。实际清理与重新部署是单独的运维动作。

这是已确认的交付范围，尚未全部完成验收。2026-12-22 的工作区已加入：旧单租户数据库的只读启动预检、空库完整初始化事务、bootstrap 账号与 membership 同事务创建、缺租户行拒绝，以及新节点/Storage 不自动授予默认租户权限。Node、Storage、Kubernetes、Slurm 的租户视图按当前有效 grant 过滤；部署列表拒绝缺少租户上下文，并移除了默认租户读取无归属部署的兜底。

验收须分别证明：旧库内容及文件元数据不变、拒绝发生在凭据写入和 agent 解包前、初始化故障后 schema 与 marker 一并回滚、重启幂等、撤权不因初始化重放而恢复。历史 SQL 修复的单元测试使用明确归属的夹具验证完整 SQL 链条；原始历史库另作启动拒绝测试，不构成旧版本升级支持。工作区的登录和会话签发已移除自动创建默认 membership 的路径：没有有效 membership 时拒绝签发凭证，读取失败直接返回错误，只有多个有效 membership 的账号允许取得无 active tenant 的受限选择会话；会话插入事务内再次校验。待选择会话只允许账号自服务和租户选择路由，公共 managementAuth 与管理员入口统一拒绝节点注册凭据、插件及业务资源访问。Bearer 的 tenant 和 membership version 必须与持久化会话精确匹配，不接受缺失 scope 的旧 JWT。会话切换已加入新会话插入与源会话撤销的同事务处理，保留源登录的绝对截止时间，提交后发布撤销事件，独立登录不随之撤销；旧凭证失效和 SSE 关闭已有定向测试。上述测试仍须在完整的 L2/L3、浏览器客户端和云端验收中复跑；平台权限分离、后台任务、客户端状态清理等尚未完成，不能把本轮定向结果视为首期交付。

### 2026-12-25 实施进度（仍未完成首期验收）

本轮已把以下后台边界接入现有实现：

- Playground 外部 AI 配置、MCP 限流、AI 助手会话和线程缓存按 active tenant 隔离；跨租户配置访问返回 404。
- 模型复制、peer sync、probe、cancel、retry、下载撤回、目录删除恢复和同步超时确认沿 deployment/model 的 tenant context 读取 Model、ModelFile、Storage，并对跨租户请求拒绝。
- SSE 日志和 terminal 长连接在运行期间定期复核 session、资源归属和节点 grant；撤权后主动断开。
- 模型来源选择和 NFS cache admission 支持 tenant scope，避免自动下载、缓存规划或驱逐把其他租户的 storage/model-file 纳入候选；下载继承者只在同一租户内选择。
- 部署创建、组件模型、placement/evaluate 和模板 artifact 的来源快照会传入模型租户，评估阶段不会因为共享节点或物理 storage 而扩大模型候选范围。
- 已补充跨租户模型来源、peer probe、缓存和后台任务的回归测试；本地 proxy/controller/api 定向测试、UI 租户/助手线程测试，以及云主机 Linux 的 store/controller/planning 定向测试通过。
- 平台租户目录、租户创建/状态变更和按目标租户的全平台审计读取现在要求显式访问原因，携带 request/correlation ID，并在成功后写入独立的 `platform.*` 审计事件；全平台审计读取必须指定 `target_tenant_id`，不会默认返回所有租户事件。已补充缺少原因/目标租户的负例测试。

当前仍未完成或未形成首期验收证据的部分：

- 仍需逐项审计 controller 中 platform maintenance 与 deployment-owned worker 的全部读取，特别是 image acquisition、cache cleanup、instance lifecycle、sleep/wake 和 failover 的撤权语义。
- L2 已在旧云主机 Linux/amd64 上完整通过。Docker L3 已在同一主机使用专用 `/run/aiseed-e2e/docker.sock` 真实执行：`internal/agent/runtime/docker`、`internal/agent/engine` 和 `test/l3` 均通过；verbose 证据为 33 个通过、0 个失败、1 个明确跳过（可选公网 registry digest 用例，未设置 `AISEED_TEST_NET=1`）。资源限制用例已真实读取并验证容器内 cgroup，KV 磁盘卸载用例也已单独复测通过；测试后无残留容器。
- 模型传输 ForTenant、GPU lease 恢复/清理、租户切换与 session 失效、SSE/terminal/MCP/AI 助手撤权、配额并发 upsert 和后台异步生命周期已有定向回归证据。UI 全量测试 4961/4961 通过；平台令牌、双标签注销、AI 助手确认卡中英文浏览器 smoke 通过。
- 200 节点纯 churn 已通过；另以 20 节点/10 个 churn 开启部署与事件读探针复测，0 个读失败。规模测试中的事件探针已改为从当前部署列表选择仍存在的 deployment，不再固定读取已删除的 ID。
- 云主机完整 API suite 有既有的 `TestSchedulingActivityAtFleetScale` 性能预算失败；本地架构检查仍有既有 UI antd 预算 `287/286`。本 ADR 不通过放宽预算来掩盖这些门禁。
- 因此本 ADR 继续保持“实施中（首期尚未完成验收）”，上述定向通过结果只证明已覆盖的边界，不代表第 9 项整体交付。

## 提议

1. 租户是数据所有权与隔离边界。默认租户用于新安装初始化；节点、物理存储、硬件与镜像等共享平台事实，与部署、账号、令牌、评测、批处理等租户数据分别归类。
2. 一个账号可以通过 membership 加入多个租户，用户名与外部身份在租户内唯一；首期产品策略默认一个账号只加入一个租户，但 schema 不阻碍后续加入多个租户。平台管理员与租户管理员的权限分开。不能从用户名、邮箱或历史请求猜测迁移归属。
3. 租户数据经绑定租户的 store 句柄读写，跨租户操作为显式且可枚举的特权接口。主库、ux.db、stats.db、VictoriaMetrics、VictoriaLogs、SSE、日志、终端、文件与导出都必须纳入隔离验收。
4. 首期先交付本地账号创建、停用/恢复、锁定/解锁、角色、密码、身份链接和租户切换，再接外部身份连接器；OIDC 放在第二阶段，本地恢复管理员不能被连接器关闭。
5. 按路由声明动作、范围与最低角色，执行时统一判断。细粒度收紧与商业策略经既有扩展接缝；空策略保持现有行为，不重复引入另一套权限框架。
6. 先实现上游已有代码的租户 cards/gpu_memory/deployments 配额与准入，明确定义待定占用、并发创建与缩减行为。按账号配额、资源范围、严格跨进程计数、计费与审批另行决策，不能从本项推定已支持。
7. 从空数据目录初始化租户 schema、身份和唯一键，覆盖版本标记、幂等、失败回滚与跨租户负例；不支持旧单租户版本原地升级，旧推理服务和节点须重新创建/纳管。缺失归属直接拒绝，不实施历史归属猜测或默认租户兜底。
8. 本项不要求恢复 dqlite 或替换现有单机架构；HA 仍归 ADR 0083。

## 已确定的设计选择

以下是已确认的设计边界；实施状态由本文件的验收说明约束：

1. 支持多租户 membership，首期默认单租户；不把账号永久限制在单一租户。
2. 首期只实现本地账号和租户切换，OIDC 放到第二阶段；SAML 不在本项范围内。
3. 保留一个不可关闭的本地 break-glass 管理员；平台管理员的跨租户访问必须走显式接口并写审计。
4. 节点和 GPU 默认是平台共享事实，通过显式 grant 控制使用；模型、部署、批处理和评测默认租户独占；Provider、Storage、Network、Kubernetes、Slurm、镜像仓库和拉取凭据按平台级、租户级或显式共享范围管理。
5. 首期只做租户级硬配额，不引入项目/工作空间、计费、成本分摊或审批超额。
6. 普通平台 API token 必须绑定单一租户；平台管理员使用独立的平台级能力，跨租户操作只能走显式接口，必须填写访问原因并写入审计。

## 首期范围的具体行为定义

下面定义“首期只规划本地账号、租户切换、角色权限、资源隔离、硬配额和审计”在产品行为上的具体含义。阶段 1 已开始实施；其余阶段仍是设计契约，不能当作当前代码已经实现。

### 1. 本地账号

- 继续使用 aiseed 现有的本地用户名、密码、`reset-password` 和本地管理员恢复流程。
- 一个本地用户由稳定的 `User` 身份表示；登录身份、租户 membership 和租户角色分开保存，不能把租户信息塞进 `User.Role`。
- 用户可以被邀请加入租户，也可以被停用、恢复、锁定和解锁。停用或锁定后不能建立新会话，已有会话按 membership 版本失效。
- 现有账号加入其他租户走邀请。目标租户管理员使用管理会话指定收件人账号 ID 和租户角色，签发时不按用户名查账号，也不检查收件账号是否存在。邀请绑定收件账号，24 小时内可用一次，目标租户管理员可以撤销。接受前重新检查签发人的有效管理员 membership 及其版本；接受人须用自己的有效管理会话提交邀请码。创建 membership、消费邀请和记录审计在同一事务；接受不切换活跃租户，用户需自行切换。
- 首个安装继续保留一个不可删除的本地 break-glass 管理员。它用于初始化租户、恢复管理员访问和处理身份配置故障，不能被 OIDC 或租户成员操作关闭。
- 普通用户必须至少有一个有效 membership 才能访问租户业务；没有 membership 时返回稳定错误码 `TENANT_MEMBERSHIP_REQUIRED`。
- 用户名、密码、session、agent 注册 token、平台 token 和 SSH 恢复凭据继续保持不同语义，不能互相替代。

### 2. 租户切换

- 租户是业务资源的隔离边界。一个用户可以有多个 membership，但每个请求只能有一个 `active tenant`。
- 登录后只有一个有效 membership 时自动进入该租户；有多个 membership 时返回可选租户列表和默认租户，服务端不能静默选择“第一个租户”。
- 切换租户必须调用显式的切换操作。服务端重新验证 membership 后签发带 `tenant_id` 和 `membership_version` 的新 session/token。
- 资源 API、文件下载、SSE、终端、日志、统计、AI 助手和 MCP 都从认证上下文读取 active tenant，调用参数不能覆盖它。
- membership 被停用、角色改变或租户被挂起后，旧 session 不能继续使用原权限；请求必须失效、降级或要求重新切换，不能依赖前端缓存自行处理。
- 普通业务请求没有 active tenant 时返回 `TENANT_CONTEXT_REQUIRED`；平台级全局接口必须显式标记为 global，不能通过缺少 tenant 绕过隔离。

### 3. 角色权限

首期固定四类角色，权限由服务端静态定义并随 DTO 下发，前端不复制授权规则：

| 角色 | 允许的操作 | 明确禁止 |
| --- | --- | --- |
| `tenant_viewer` | 查看本租户资源、已授权节点和审计摘要 | 创建、修改、删除资源；管理成员、凭据和配额 |
| `tenant_operator` | 创建、修改、删除本租户模型、部署、批处理和评测 | 修改成员、角色、授权、凭据和配额 |
| `tenant_admin` | 管理成员、角色、租户资源授权、凭据和配额；执行租户内资源操作 | 自动访问其他租户；修改平台级节点事实 |
| `platform_admin` | 通过显式平台接口管理租户、平台节点和跨租户运维 | 不能把跨租户权限隐式带入普通租户 API |

授权顺序固定为：认证有效 → 租户 active → membership 有效 → 路由动作允许 → 资源属于当前租户或有 grant → 资源状态允许动作。

- 普通用户访问其他租户的资源统一按 404 处理，避免通过错误差异枚举资源 ID。
- 403 只用于已确认属于当前租户、但当前角色没有该动作的情况。
- 平台管理员跨租户操作必须走专门接口，并记录审计；不能给普通请求附加一个任意 `tenant_id` 就获得跨租户能力。

### 4. 资源隔离

资源按归属分成三类：

1. **租户独占资源**：部署、实例生命周期、模型、模型文件引用、批处理、评测运行、租户自有 Provider、API key、普通平台 token 和租户级凭据。它们必须能从持久化记录直接解析 `tenant_id`，或通过受控父资源解析，不能只按裸 ID 查询。
2. **平台共享事实**：节点、GPU、agent 连接、运行时探针、节点健康和平台镜像目录。它们不属于某个租户，租户通过显式 `TenantResourceGrant` 获得使用范围。
3. **平台级可授权资源**：Provider 账号、Kubernetes/Slurm 连接、Storage、Network、镜像仓库和拉取凭据等由平台维护的资源。它们可以保持平台归属，也可以创建租户独占实例；共享时必须显式 grant，租户不能读取平台凭据。
4. **共享只读资源**：内置 inference model/spec 和只读镜像目录。租户可以读取被允许的内容，不能修改平台事实。

隔离必须覆盖主库、`ux.db`、`stats.db`、VictoriaMetrics、VictoriaLogs、文件路径、模型传输、日志 tail、SSE、缓存、终端和导出。缓存键、临时目录和流连接不能只使用资源 ID，至少要包含租户范围或使用已验证的父资源范围。

节点/GPU grant 被撤销后，新的调度和终端操作必须拒绝；已完成的历史记录仍然保留原租户和授权事实。运行中的实例、节点、审计事件和已完成评测不能通过普通资源转移接口改变归属。

#### 推理服务的租户模型

现有产品中的“推理服务”对应 `Deployment`，不是一个无主的平台全局对象。因此：

- 每个用户创建的推理服务必须绑定一个 `tenant_id`，且整个生命周期只属于这个租户。
- 推理服务的实例、副本、实例事件、启动事实、日志、终端、模型文件引用、评测关联和推理服务令牌，都通过该 deployment 继承同一个租户范围；不能只按 deployment ID 或 instance ID 跨租户读取。
- 两个不同租户可以创建同名推理服务，也可以使用相同的对外 `served_name`。网关先从推理服务令牌解析租户，再在该租户范围内解析 served name；不能用一个租户的令牌调用另一个租户同名服务。
- 推理服务列表、详情、创建表单候选、试验场、批处理、评测、AI 助手内部推理服务候选和 MCP 结果，只返回当前 active tenant 可见的 deployment。
- 平台管理员查看其他租户的推理服务必须使用显式的跨租户管理接口；普通的 deployment API、AI 助手接口和 MCP 工具不能通过参数扩大查询范围。
- 推理服务创建、扩容、缩容、休眠、唤醒、删除和节点变更都在所属租户的角色、节点 grant 和配额范围内判断。`deployments`、`instances`、`gpu_cards`、`gpu_memory_bytes` 和 `benchmark_gpus` 配额都计入所属租户。
- 运行中的推理服务不能通过普通资源转移接口改变租户归属。首期只允许在明确的迁移流程中处理已停止且满足依赖检查的可转移资源；迁移必须原子、可审计，不能留下跨租户的实例、日志或令牌。

推理服务依赖的资源需要区分：

| 对象 | 租户归属 | 其他租户是否可见 |
| --- | --- | --- |
| `Deployment`、实例、副本和服务令牌 | 创建它的租户独占 | 不可见；跨租户普通查询返回 404 |
| 用户模型、模型文件引用、租户自有 Provider 凭据 | 所属租户独占 | 不可见 |
| `InferenceModel`、`InferenceSpecRow`、内置推理模板和公共 runner 镜像 | 平台共享、只读 | 可见，但只能作为创建服务的候选，不能修改平台记录 |
| Node、GPU、agent 连接和节点健康 | 平台共享事实 | 只有获得 node grant 且具备 `node.use` 的租户可用于调度；健康详情按权限返回 |
| 服务运行日志、指标、事件和审计 | 按 deployment 绑定租户 | 只允许所属租户和具备显式跨租户权限的平台管理员读取 |

因此，答案不是“所有租户看到完全相同的推理服务”，而是：**所有租户可以看到相同的平台模型目录和推理模板，但每个租户只能看到、管理和调用自己拥有或被明确授权的推理服务。**

#### 全平台资源隔离清单

第 9 项不能只隔离 deployment 列表。下面的对象都必须在设计和验收中明确归属；“通过父资源推导”也必须在服务端完成，不能由调用方提交一个 owner 字段自证。

| 资源类别 | 典型对象 | 归属 | 隔离要求 |
| --- | --- | --- | --- |
| 身份与成员 | `User`、`Identity`、`TenantMembership`、角色绑定 | 用户/租户 | 只能管理当前租户成员；登录、停用、角色变化使相关 session 失效 |
| 会话与管理凭证 | `ManagementSession`、平台 token、API key | 租户；平台管理员有显式全局接口 | token 必须绑定租户或显式管理范围；不能因同一用户而跨租户复用 |
| 推理凭证 | `gw_` 推理服务令牌、部署 grant | 租户 | 只能列出和调用本租户 deployment；撤销、暂停、过期只影响新认证 |
| 推理服务 | `Deployment`、实例、副本、实例事件、路由表 | 租户独占 | 列表、详情、扩缩容、休眠、终端、删除均带 tenant scope |
| 模型与文件 | 用户模型、模型文件、下载任务、复制任务、校验记录 | 租户独占；平台目录共享只读 | 文件路径、下载状态、删除和存储占用不能跨租户；共享物理存储也不能共享租户引用 |
| Provider 与云资源 | Provider 账号、租机请求、云实例、云厂商资源 ID、SSH 凭据引用 | 平台级、租户独占或显式共享 | 租户只能看到被授予的资源视图，不能看到平台凭据、其他租户实例或费用相关信息 |
| 批处理 | `BatchFile`、`Batch`、批处理输出和错误文件 | 租户独占 | 文件上传、任务状态、取消、输出下载和模型解析均按租户过滤 |
| 评测 | `BenchmarkRun`、`BenchmarkPoint`、数据集引用、报告和导出 | 租户独占 | 评测只能使用本租户有权访问的 deployment、节点和数据；结果和报告不能互见 |
| AI 助手 | AI 配置、内部 deployment 选择、会话、消息、附件、工具调用记录 | 租户级；平台可提供默认模板 | 助手继承调用者 Principal；不能通过工具参数切换租户或读取其他租户会话；外部集成密钥归租户 |
| 节点与 GPU | Node、GPU、agent 连接、运行时探针、节点健康 | 平台共享事实 | 通过 node/GPU grant 和 `node.use` 授权；租户只能看到授权范围 |
| 共享目录 | `InferenceModel`、`InferenceSpecRow`、内置模板、公共 runner 镜像 | 平台共享只读 | 所有租户可看到同一版本的公共候选，但不能修改、删除或把平台资源伪装成自己的资源 |
| 存储 | 租户存储、共享存储、缓存副本、挂载记录 | 租户独占或显式共享 | 挂载、清理、容量统计和物理路径访问均按 grant；租户删除不能误删其他租户仍在使用的数据 |
| 网关与请求记录 | served name、请求记录、trace、用量、优先级和限流状态 | served name 和请求记录按租户 | `/v1/models`、请求查询、用量和导出只返回当前 key 的租户范围；路由缓存不能混租户 |
| 日志与指标 | VictoriaLogs、VictoriaMetrics、ux.db、stats.db、部署日志和指标 | 平台事实 + 租户维度 | 节点健康可平台共享；deployment、请求、用量和应用日志必须绑定租户，查询和导出不得跨租户 |
| 流与临时状态 | SSE、WebSocket、terminal session、model/image stream、下载锁、内存缓存 | 继承所属租户 | 建立连接时绑定 Principal；重连、取消、缓存键和临时目录必须再次验证租户，不能只凭裸 ID |
| 配额与授权 | `QuotaPolicy`、`QuotaUsage`、`QuotaReservation`、`TenantResourceGrant` | 租户/平台授权关系 | 配额和 reservation 按租户原子更新；grant 的创建、撤销和过期写审计 |
| 审计 | `AuditEvent`、导出任务、保留策略 | 事件所属租户；平台管理员访问为显式跨租户事件 | 记录 actor、tenant、resource 和结果；敏感凭证与文件内容不得进入事件 |

凭证必须遵守更具体的范围规则：

- `gw_` 推理服务令牌创建时绑定当前 active tenant。未限制 deployment 的 key 也只能调用该租户的 deployment；限制型 key 的 deployment grants 必须全部属于同一租户。删除 deployment、撤销 grant 或租户挂起后，`/v1/models`、`/v1/key`、批处理、文件和推理请求都不能返回或调用其他租户资源。
- 普通 `gwp_` 平台 token 默认绑定一个 tenant 和创建者的 membership scope。用户切换 active tenant 不会改变既有 token 的归属；平台管理员跨租户操作使用独立的平台级能力，只能调用专门接口，必须填写访问原因并产生审计事件。
- API key 和平台 token 不能因为属于同一个 `UserID` 而互相继承租户范围；认证时必须同时检查 token scope、当前 membership 和资源归属。
- 多租户模式下不能通过服务名猜测匿名调用的租户。若开启现有 `inference_open_access`，必须明确它只适用于单租户兼容模式，不能作为多租户隔离下的默认路径。

以下几类事实可以保持平台范围，但查询结果必须按租户权限裁剪：节点总体健康、驱动版本、平台镜像版本、公共模板版本和系统级容量。任何“平台共享”都只表示归属和维护者是平台，不表示租户可以修改、管理或读取所有关联的运行数据。

#### 智算节点和 GPU 的租户隔离

节点不是租户资源，而是平台的共享计算事实。租户隔离通过“授权范围 + 调度过滤 + 运行时设备授予 + 访问边界”共同完成，不能只在前端隐藏节点名称。

- `Node`、`GPU`、agent 连接、驱动探针、硬件健康和节点级容量继续由平台持有，不直接写入某个租户的 owner。
- `TenantResourceGrant` 允许平台管理员把一个节点或指定 GPU 授权给租户。节点级 grant 表示租户可以使用该节点上符合条件的 GPU；GPU 级 grant 只允许使用列出的设备。grant 至少包含租户、资源类型、资源 ID、允许动作、状态、创建者和时间范围。
- 租户创建或扩容推理服务时，服务端只把当前 active tenant 的有效 grant 作为调度候选。请求中传入的 node ID、GPU ID 或标签不能绕过 grant；没有 `node.use` 的节点不进入候选、估算、预留或实际启动流程。
- 调度预留同时绑定 tenant、deployment、node 和 GPU 资源。配额账本、dGPU 切片额度、整卡占用和实例数量都按租户及资源事实更新，不能因为两个租户使用同一节点而互相覆盖账本。
- 如果运行时或硬件后端能够提供设备级隔离（例如受支持的 dGPU slicing backend），调度器可以按声明的切片能力分配；只有统计能力、没有实际设备访问隔离的后端不能被标记为可跨租户共享。无法安全切片时必须退回整卡独占或拒绝调度，不能把软限制当成隔离。
- agent token 仍然是节点注册凭据，不携带用户租户。agent 只执行 server 根据已验证 tenant、grant 和 deployment 生成的设备授予；agent、CLI、AI 助手和 MCP 都不能自行指定更高权限的租户或设备。

租户能看到的节点信息也必须受授权范围限制：

| 场景 | 租户可见内容 | 租户不可见内容 |
| --- | --- | --- |
| 计算节点列表 | 已授权节点的显示名、可用能力、调度状态和必要的容量摘要 | 未授权节点、SSH 地址、恢复凭据、其他租户的 deployment/instance 详情 |
| GPU 列表和候选 | 已授权 GPU 的厂商、显存、切片能力、可用状态和调度原因 | 未授权 GPU、其他租户的占用者身份、宿主机设备路径 |
| 运行状态 | 本租户 deployment 的实例、事件、日志和指标 | 其他租户实例的日志、终端、指标、文件和容器 ID |
| 终端 | 仅本租户拥有的实例容器，且受角色和 deployment 状态限制 | 节点宿主机 shell、其他租户容器、agent 控制面通道 |

撤销 grant 后，新的创建、扩容、迁移、唤醒和终端连接必须立即拒绝。已有运行中实例不应被普通撤销操作突然杀死；服务端应将其标记为不可扩展并进入受控 drain，平台管理员才可以执行带审计的强制停止。节点下线、租户挂起或安全事件可以触发平台级强制停止，但该动作必须记录原因和审计事件。

节点健康、驱动探针和平台容量可以作为平台范围事实保留在观测系统中，但面向租户的查询必须在服务端按 grant 和 deployment tenant 过滤。日志、指标、终端、模型目录和临时文件路径不能仅凭 node ID 隔离，必须同时验证 deployment/tenant 范围。

本项所说的共享节点隔离首先是控制面、调度面、设备授予、数据访问和运维入口的隔离，不把普通 Linux 主机、容器运行时或 GPU 驱动本身假设成抵御恶意租户的绝对安全边界。若部署场景要求租户代码彼此对抗，只有具备独立 VM/节点，或具备经过验证的 namespace、seccomp、LSM、网络策略和设备隔离能力的 runtime 才能作为共享池；仅有 cgroup、环境变量或 `CUDA_VISIBLE_DEVICES` 之类软限制的节点不能对外声明为强隔离共享节点。

#### 租户上下文传播与终端边界

- controller、batch、benchmark、模型下载、云租机、定时任务和所有后台重试都必须持久化并传播 `tenant_id`、owner kind/id 和 request/correlation ID；worker 不能接受调用方临时覆盖租户。
- SSE、WebSocket、terminal、model/image stream、日志 tail 和实时指标流在建立、重连、取消和读取缓存时都重新校验 Principal、tenant 和资源归属；流连接不能只凭裸资源 ID 恢复。
- 普通租户默认不能访问宿主机终端，只能访问本租户拥有或获授权的 deployment/container terminal。平台管理员的 host terminal 必须走平台专用接口、填写访问原因并写入审计。
- 租户终端不能访问其他租户容器、进程、设备、挂载目录或 agent 控制面；高风险终端能力默认关闭，授权和实例状态由服务端下发并在连接期间复核。
- 监控、日志、请求记录、统计和缓存都必须带租户范围。底层可以共享主库、`ux.db`、`stats.db`、VictoriaMetrics 和 VictoriaLogs，但租户查询必须由服务端强制过滤，缓存键至少包含租户范围。

### 5. 租户级硬配额

租户配额是首要硬上限；首期不引入项目或工作空间配额。用户或 API key 可以有更小的子配额，但任何子配额都不能超过租户剩余配额。计划支持以下维度：

- `gpu_cards`：租户占用的物理 GPU 卡数。
- `gpu_memory_bytes`：租户调度账本中的显存上限。
- `cpu_millicores`：租户可保留和运行的 CPU 上限。
- `memory_bytes`：租户可保留和运行的内存上限。
- `instances`：非终态实例数量。
- `deployments`：非删除部署数量。
- `model_storage_bytes`：租户独占模型文件的有效字节数。
- `benchmark_gpus`：评测运行申请的 GPU 数量。
- `concurrent_requests`：租户同时处理的请求数。
- `batch_benchmark_concurrency`：租户批处理和评测任务的并发数。

配额是硬拒绝：超过上限时创建、扩容或下载操作返回 `QUOTA_EXCEEDED`，不能由 UI 静默降级或自动替换资源。错误参数至少包含维度、上限、已使用量、请求量和可用量；`tenant_id` 只用于内部审计和服务端诊断。

所有会增加占用的入口都使用同一个 reservation 流程：事务内创建 `reserved` reservation 并条件更新 usage；资源真正运行后转为 `running`；释放开始时转为 `releasing`，完成后转为 `released`。失败、取消、超时和重启恢复必须幂等地释放 reservation，不能通过重复请求留下悬挂占用。`reserved` 和 `running` 都计入硬配额；API key admission 是租户配额下的子限制，不能绕过租户上限。

API key 的请求速率和并发 admission 继续保持现有语义，不在本 ADR 中冒充商业配额。计费、审批超额、成本分摊和跨租户配额转移不属于首期。

### 6. 审计

审计用于回答“谁在什么租户中、通过什么身份、对什么资源做了什么、结果如何”。至少记录：

- 登录成功/失败、session 失效和租户切换。
- 成员邀请、停用、恢复、角色变更和身份绑定/解绑。
- 资源创建、修改、删除、共享授权、授权撤销和资源转移。
- 配额修改、配额拒绝、权限拒绝和平台管理员跨租户访问。
- 凭据、API key、平台 token 的创建、撤销和过期处理。

每条事件包含 actor、身份类型、tenant、resource、动作、request/correlation ID、结果 code、访问原因（跨租户操作必填）和最小必要参数。审计事件使用具名的 `AuditEvent` 持久化模型，采用追加写入；业务代码不得修改或删除既有事件。租户只能查询本租户事件，平台审计管理员才能查询全平台事件。

审计保留策略由平台配置，达到保留期后只能由受控清理任务删除，并为清理动作生成新的审计事件。导出或归档必须保留事件完整性证据，使用连续哈希或签名校验检测篡改。

密码、token、Provider key、SSH 私钥、完整 prompt、文件内容和完整 URL query secret 永远不能进入审计记录。指标只能使用受控的低基数标签，租户 slug、用户输入和资源 ID 放在审计详情中而不是指标标签中。

## 首期明确不包含的内容

- OIDC、SAML 和自动域名入租户；OIDC 进入后续阶段。
- 项目、工作空间、组织层级和成员级配额。
- 计费、成本分摊、资源市场和审批超额。
- 自动跨租户资源复制、跨站点复制和 HA 控制面集群。
- 通过前端参数、AI 助手参数、MCP 参数或 CLI 参数临时扩大租户权限。

## 与既有 ADR 的优先级和冲突审查

本节是 2026-12-21 对现有 ADR 的一致性审查结果。凡是涉及身份、资源归属、授权范围、配额、日志/指标、助手或后台任务的旧决策，都必须按本 ADR 的租户边界解释；旧 ADR 中把 `UserID`、API key、站点或全局名字当作唯一隔离边界的表述，只保留其当前单租户实现事实，不能继续作为多租户设计依据。

| ADR | 结论 | 统一规则 |
| --- | --- | --- |
| 0041 | 已对齐 | 平台 token 已按单租户绑定；平台管理员跨租户使用独立能力、目标租户、原因和审计。 |
| 0073 | 需修订 | `user_id` 只能是租户内的次级归属；新 API key 和批处理必须绑定租户，不导入旧 `user_id=0` 数据，不增加认领或历史归属回填。 |
| 0081 | 需修订 | 插件角色绑定必须继承 active tenant 和 membership；角色授权不能绕过租户资源范围，平台管理员的跨租户操作仍走专用接口。 |
| 0088 | 需补充边界 | 站点级共享注册令牌和节点 UUID 是平台接入事实，不提供租户业务访问；节点/GPU 使用权由本 ADR 的 grant 决定。 |
| 0089 | 需修订 | “暂不建立租户模型”只描述当时的实现状态；现在的多租户设计以本 ADR 为准，不能再把未来组织模型留成任意重选。 |
| 0092 | 需修订 | 已确认的拒绝记录传播 tenant context；认证失败或无法可靠判断归属时保持未知，不能猜测租户。 |
| 0093 | 需补充边界 | 每 token 的并发/RPM 是租户硬配额之下的子限制，不能替代或突破租户配额。 |
| 0094 | 需修订 | served name 接管只允许在同一租户内移动授权；名字唯一性和路由缓存按 `(tenant_id, served_name)` 解释。 |
| 0095 | 需补充边界 | CPU/内存限制是容器执行约束，不替代租户硬配额、资源 grant 或跨租户隔离。 |
| 0097 | 需修订 | 队列、冲突判断、评测报告和后台执行器必须携带 tenant context；当前单租户测试不能证明多租户隔离。 |
| 0099 | 需修订 | 模型、存储、挂载和删除操作按租户或显式共享 grant 隔离；共享物理存储不等于共享租户数据。 |
| 0100 | 需修订 | `/serve`、`/v1/models`、key 能力查询和路由缓存都按令牌 tenant scope 解析，同名服务允许跨租户存在。 |
| 0101 | 需修订 | 助手受控修改继承 Principal、active tenant、membership 和资源授权；审计事件必须带 tenant。 |
| 0106 | 已对齐 | 外部配置、内部 deployment 选择、会话和工具权限属于租户；平台模板不得携带租户密钥或业务会话。 |

未列出的 ADR 没有另行定义所有权或授权边界；其资源只要通过上述对象访问，就自动继承本 ADR 的租户上下文。若旧文档与本节冲突，以本 ADR 为准，实施时必须修改旧文档或在其正文明确标注该覆盖关系，不能以“当前代码仍是单租户”为理由保留相反设计。

## 实施前仍需明确的设计问题

前面的范围已经定义了主要隔离边界，但以下问题如果不提前定下来，容易在后台任务、运维和数据生命周期中重新产生跨租户漏洞。它们仍属于设计审查，不代表当前代码已经支持。

| 问题 | 必须明确的行为 | 首期建议 |
| --- | --- | --- |
| 租户生命周期 | `active`、`suspended`、`deleting` 的转移条件；挂起时新请求、运行实例、下载和调度如何处理；删除后的保留期和恢复窗口 | 挂起立即拒绝新写入，保留可审计的只读查询；删除先进入 `deleting`，异步清理并提供可配置保留期，不能直接物理删除正在使用的数据 |
| 租户创建与首个管理员 | 谁能创建租户、首个管理员如何绑定、邀请是否有过期时间、最后一个管理员能否被移除 | 只有 platform admin 创建租户；首个管理员必须显式绑定；邀请一次性、限时且可撤销；禁止移除最后一个租户管理员 |
| Membership 和默认租户 | 多 membership 的默认值、切换失败时的回退、角色变化如何影响旧 token、用户离开租户后的资源处理 | 默认租户只影响登录初始选择，不影响 token scope；membership 删除立即撤销该租户权限，资源由租户管理员处理 |
| 异步任务和后台 worker | controller reconcile、模型下载、批处理、评测、云租机、定时休眠等任务如何携带 tenant context；重试和队列是否会串租户 | 每个 job 持久化 `tenant_id`、owner kind/id 和 request ID；worker 不接受调用方临时覆盖；重试必须幂等并重新校验 membership/grant |
| 唯一键和命名空间 | slug、用户名、deployment name、served name、模型 ID、文件名、API key 前缀和外部资源 ID的唯一范围 | 租户业务名称默认租户内唯一；平台级标识全局唯一；数据库唯一索引必须与实际范围一致，错误不能泄露另一个租户的存在 |
| 备份、恢复和导出 | 全平台备份是否包含所有租户；能否只恢复一个租户；导出文件如何防止携带其他租户数据；备份中的密钥如何保护 | 先实现全平台加密备份和审计恢复；租户级导出必须服务端重新按 scope 生成；单租户恢复另立设计，不允许直接拷贝 SQLite 文件绕过授权 |
| 密钥和敏感配置 | Provider key、SSH 凭据、API key 哈希、模型下载凭据、agent 凭据的加密、展示、轮换和日志脱敏 | 明文只在创建时显示一次；服务端存加密或哈希值；租户管理员不能读取其他租户或平台密钥明文；agent 只收到执行所需的最小短时凭据 |
| 网络和运行时边界 | 同一节点的容器能否互通、租户 egress 是否受限、共享存储和 host network 是否允许、恶意代码的威胁模型 | 先明确共享节点是管理隔离还是强安全隔离；强隔离场景要求独立节点/VM 或经过验证的 runtime，不能把软设备掩码当作安全边界 |
| 资源公平与噪声邻居 | 除硬配额外，租户级并发、队列、GPU 调度优先级和单租户突发流量如何限制 | 先保留 API key 的 admission，并增加租户级聚合统计和可选并发上限；调度不得让一个租户长期饿死其他租户 |
| 平台管理员和支持操作 | 是否允许临时 impersonation、需要记录哪些原因、能否下载租户数据、紧急停止如何授权 | 不提供隐式 impersonation；跨租户读写使用显式接口、理由、request ID 和完整审计；宿主机终端只属于平台运维边界 |
| 外部回调和集成 | 云厂商回调、Webhook、通知、OIDC 回调、镜像仓库和对象存储 URL 如何绑定租户；回调重放如何防止串租户 | 每个回调保存 tenant scope 和签名密钥；回调处理先验证签名、租户和资源状态；不接受只带裸资源 ID 的回调 |
| 前端和客户端状态 | 浏览器 localStorage、SSE、WebSocket、分页缓存和 URL 参数在切换租户时如何清空；CLI 配置如何选择 active tenant | 切换租户时清理租户相关缓存和连接并重新加载；CLI 未指定租户时使用显式配置，禁止取“第一个租户” |
| 观测、告警和高基数 | 租户标签如何进入指标、日志检索和告警；如何避免 tenant slug、资源 ID 造成高基数；平台管理员是否可看聚合数据 | 受控 tenant 维度进入查询和审计，指标只用低基数 ID/枚举；跨租户聚合必须经过平台权限，详细数据仍按租户过滤 |
| 跨租户共享与转移 | 共享服务是否允许只读调用、共享存储如何计费、资源转移是否需要双方确认、转移中的实例如何处理 | 首期默认不共享租户业务资源；节点/GPU 只做显式 grant；模型、存储和部署转移另立流程，运行中资源禁止直接转移 |

## 规划中的实施顺序

冲突审查完成后，实施顺序固定为下面的阶段。每一阶段都必须先完成数据、API、后台任务和 UI 的边界，再进入下一阶段；不能先给单个资源补 `tenant_id`，再把同一资源的列表、缓存、流和后台任务留到以后。

### 阶段 0：决策和基线门禁（当前已完成）

- 以本 ADR 作为租户身份、资源归属、角色、grant、硬配额和审计的权威来源。
- 已修订 0073、0081、0088、0089、0092、0093、0094、0095、0097、0099、0100、0101、0106 的冲突或缺口。
- 固定当前代码仍是单租户的事实：在实现租户隔离前，不得把现有测试或 UI 解释为多租户能力。
- 门禁：`make check-doc-links`、`git diff --check` 通过，且没有未记录的相反 ADR。

### 阶段 1：身份、租户和 Principal

- 增加 `Tenant`、`TenantMembership`、membership 状态/版本和 active tenant 会话语义；保留不可关闭的本地 break-glass 管理员。
- 明确 `Principal` 结构，至少携带 user、active tenant、membership、角色、凭证类型、平台能力和 request/correlation ID。
- 登录、登出、租户列表、显式切换、membership 失效和会话版本变化先形成 API 契约；普通 token 绑定单一租户，不能随 active tenant 切换。
- 门禁：没有 active tenant 或有效 membership 的请求在业务入口前失败；切换租户后旧 session、SSE、WebSocket 和确认卡不能继续使用旧权限。

#### 阶段 1 设计契约（仅设计，不代表代码已实施）

**持久化事实。** 首期固定四类身份事实，不能互相混用：

| 事实 | 最小字段 | 约束 |
| --- | --- | --- |
| `Tenant` | `id`、稳定 `slug`、显示名、状态、创建/更新时间 | `slug` 全平台唯一；首期状态至少有 `active`、`suspended`、`deleting`；删除不直接复用旧 ID。 |
| `TenantMembership` | `tenant_id`、`user_id`、角色、状态、`version`、创建/更新时间 | `(tenant_id, user_id)` 唯一；停用、锁定、角色变化都递增 `version`；membership 不是用户身份。 |
| `ManagementSession` | `user_id`、`active_tenant_id`、`membership_version`、过期/撤销字段 | session 只保存一个 active tenant；切换租户必须签发新 session 或等价的新版本，不能原地修改旧权限。 |
| `Principal` | user、tenant、membership、角色、凭证类型、平台能力、request/correlation ID | 只存在于请求上下文和受控后台任务中；调用方不能从 body、query 或工具参数覆盖。 |

现有 `User` 继续表示稳定本地账号；`User.Role` 不能承载租户角色。现有平台 token、推理 API key、agent token 和 SSH 恢复凭据继续保持独立用途，其中普通平台 token/API key 必须绑定单一 tenant。平台管理员的全局能力不写入普通 membership，而是独立的 capability。

**登录和切换接口。** 设计阶段先固定行为契约，不冻结具体 HTTP 路径名：

1. 登录成功后返回用户身份、有效 membership 列表、默认租户提示和当前 session；只有一个有效 membership 时可自动进入它，有多个时必须让客户端显式选择。
2. 租户切换只接受服务端返回的 `tenant_id`，重新验证 membership 后签发新 session，并返回新的 `membership_version`、角色和能力字典。
3. 退出、停用 membership、锁定用户、角色变化、租户挂起和管理员撤销 session 都必须使旧 session 失效；后台连接在下一次鉴权或心跳时收到稳定错误码并关闭。
4. 普通业务 API、AI 助手、MCP、SSE、WebSocket、终端和文件流都从 Principal 取 active tenant；请求体中的 `tenant_id` 只能被平台专用接口读取，普通接口必须拒绝或忽略并记录参数错误。

**稳定错误码。** 阶段 1 至少固定以下错误码，并由 server messages 统一产出：

- `TENANT_CONTEXT_REQUIRED`：请求没有 active tenant；
- `TENANT_MEMBERSHIP_REQUIRED`：用户没有该租户的有效 membership；
- `TENANT_MEMBERSHIP_INACTIVE`：membership 已停用、锁定或版本过期；
- `TENANT_SUSPENDED`：租户不接受新的业务写入或运行请求；
- `TENANT_SWITCH_REQUIRED`：存在多个 membership，但客户端没有显式选择；
- `CROSS_TENANT_ACCESS_DENIED`：普通接口试图访问其他租户资源；对资源枚举类请求仍按 404 处理。

**初始化和凭证。** 空库初始化默认租户、本地恢复管理员及明确的 membership；会话和普通 token/API key 在签发时绑定有效租户，不接受旧凭证或兼容窗口。初始化失败时，身份表、membership 和版本 marker 按同一事务回滚；重启后可重复初始化。

**阶段 1 验收负例。** 必须证明：

- 同一用户切换租户后，旧 session、旧 SSE/WebSocket、旧助手确认卡和旧后台请求不能继续使用原租户权限；
- membership 停用、角色改变和租户挂起会在服务端立即收紧，而不是等待前端刷新；
- 普通 token/API key 不能通过改变 active tenant 或提交任意 `tenant_id` 访问另一租户；
- 多 membership 登录不会静默选择第一个租户；
- 无 membership、无 active tenant、过期版本和未知租户都返回稳定错误码，且不泄露其他租户是否存在；
- 平台管理员的跨租户接口必须显式提交目标租户、访问原因和 request ID，并生成审计事件。

### 阶段 2：租户上下文和存储边界

- 给所有租户独占实体建立明确的 owner 关系；平台共享事实（Node、GPU、agent、公共模板）使用显式 `TenantResourceGrant`，不伪造租户 owner。
- 将 tenant scope 贯穿 store、API、controller、proxy、后台 worker、缓存键、临时目录、文件传输、SSE、WebSocket、日志和指标查询。
- 所有 `List*`、`Get*`、按名称查询和批量筛选都必须接收已验证的租户范围；调用方提交的任意 `tenant_id` 不能覆盖认证上下文。
- 门禁：同一资源 ID、同名 served name、同一路径和同一缓存键的跨租户负例全部返回 404/拒绝；平台接口与普通租户接口分离。

#### 阶段 2 设计契约（仅设计，不代表代码已实施）

**资源归属分类固定为三类：**

1. **租户独占资源**：`Deployment`、实例、模型、模型文件引用、批处理、评测、AI 配置、API key、普通平台 token、请求记录和租户凭据。记录必须直接带 `tenant_id`，或通过受控的租户父资源解析；不能只凭裸 ID 读取。
2. **平台共享事实**：Node、GPU、agent session、驱动探针、节点健康、公共模板和公共 runner 镜像。它们不带租户 owner，租户使用必须通过 grant；平台事实的展示仍按调用者权限裁剪。
3. **显式共享资源**：Provider、Storage、Network、Kubernetes、Slurm、镜像仓库和拉取凭据等可以由平台持有，也可以创建租户独占实例。共享使用必须有 `TenantResourceGrant`，不能用“同一用户”或“知道资源 ID”代替授权。

**`TenantResourceGrant` 最小契约：**

```text
tenant_id, resource_type, resource_id,
actions, status, valid_from, valid_until,
created_by, revoked_at, version
```

`actions` 只允许服务端声明的动作集合，例如 `read`、`use`、`manage`、`terminal`；grant 不能授予平台管理员能力，不能跨资源类型推导权限。调度、文件访问、终端连接、后台重试和流重连都必须重新检查 grant；撤销只阻止新操作，运行中实例进入受控 drain，不由普通撤销直接杀死。

上述 `actions` 是逻辑动作集合，按工程的类型化存储规约持久化为 `action_read`、`action_use`、`action_manage`、`action_terminal` 布尔列。替换授权必须同时写入 false 值以清除旧权限；不持久化派生的动作包含关系，也不用可按内容查询的 JSON 动作列表。

**读写接口规则：**

- Store 的 `List*`、`Get*`、按名称查询、批量筛选和删除前复查必须接收已验证的 tenant scope 或显式平台 scope；禁止保留一个无 scope 的通用方法供业务调用。
- API handler 只从 Principal 取得 tenant，不接受 body、query、header 或工具参数覆盖；平台接口使用独立路由和 capability。
- 资源通过父对象继承租户时，服务端先读取父对象并验证归属，再读取子对象；调用方不能提交一个新的 owner 字段自证归属。
- 普通租户访问其他租户的资源、未知资源和无权 grant 统一按 404 或稳定的资源不可见错误处理；只有已经确认属于当前租户、但角色不足时才返回 403。
- 事务中的创建、更新、删除和事件发布必须使用同一租户事实；事件在事务提交后发布，不能先发布再补租户。

**缓存、流和临时文件规则：**

- 缓存键至少包含 tenant、资源类型、资源 ID、版本和必要的凭证范围；不能只使用 deployment ID、served name、文件路径或 API key 前缀。
- SSE、WebSocket、terminal、model/image stream 和下载锁在建立时绑定 Principal；重连、续期、取消和完成回执再次验证 tenant、membership、grant 和资源版本。
- 临时目录、上传分片、导出文件和后台工作目录使用租户隔离的根路径；路径名不能由租户直接拼接，清理任务必须按持久化 owner 和操作 ID 删除。
- 租户切换、membership 失效、grant 撤销和租户挂起会使旧连接在下一次控制帧或心跳时失效；旧连接不能因为仍持有裸资源 ID 而继续工作。

**后台任务规则：**

每个 controller reconcile、模型下载/复制、批处理、评测、云租机、定时休眠、日志/指标导出和重试任务都必须持久化 `tenant_id`、owner kind/id、grant 版本和 request/correlation ID。worker 只接受任务中持久化的 scope，不接受调用方临时覆盖；重试先重新验证 membership、tenant 状态、grant 和资源版本，再执行幂等动作。无法恢复租户上下文的旧任务进入隔离队列，由平台管理员显式处理。

**阶段 2 验收负例：**

- 两个租户拥有相同的 deployment ID、served name、模型文件名或缓存键前缀时，列表、详情、下载、日志、终端和导出都不能互见；
- 删除或撤销 grant 后，新建、扩容、唤醒、文件流、终端和后台重试立即拒绝，已有运行实例按受控 drain 处理；
- 通过父资源 ID、路径别名、迟到 SSE、旧 WebSocket、过期下载锁或重放操作 ID 不能绕过租户检查；
- 资源转移、共享存储和平台管理员跨租户访问都必须经过专用流程，普通 API 不能通过增加 `tenant_id` 参数实现；
- server 重启、worker 重建和缓存失效后，任务仍保持原租户，无法恢复的任务不会落入默认租户。

### 阶段 3：全新安装、初始化与失败恢复

本阶段取代原“历史迁移和回滚保护”，不再交付旧单租户数据库升级。

- 空库创建租户、membership、grant、quota、audit 及业务 schema，租户业务唯一键直接采用真实范围；节点 UUID、agent token hash 等平台标识保持全局唯一。
- 初始化仅创建默认租户与恢复管理员的必要身份事实，不为全部节点、GPU、存储、Kubernetes 或 Slurm 资源生成隐式默认租户 grant。
- 所有业务创建入口明确取得 tenant 或已验证的租户父资源；缺少归属的后台任务停止并记录原因，不由 worker 补入默认租户。
- 保留 schema 版本 marker、幂等和失败回滚；不再新增历史归属批次、旧 ID 映射、旧凭证转换或隔离区恢复表/接口。
- 旧数据目录在业务服务、agent 纳管与后台任务启动前拒绝打开，不覆盖、不自动清空。

#### 阶段 3 设计契约（仅设计，不代表代码已实施）

**初始化顺序：** 检查数据目录及版本 → 创建 schema 与身份根 → 校验租户范围唯一键及父子引用 → 提交版本 marker → 启动业务服务与后台任务。任何一步失败都不得对外暴露部分初始化状态。

**恢复和降级：** 数据库事务失败、进程崩溃或磁盘空间不足后，使用多租户版本自己的 committed schema 状态恢复。重复启动不复制租户、membership 或凭证；不恢复老版本无租户资源，也不允许旧二进制把新库当作全局数据读取。

**阶段 3 验收负例：**

- 空库初始化结果、唯一索引、版本 marker 与重复执行保持一致；
- 注入初始化/演进迁移中途失败，schema 与 marker 一起回滚，后续启动能够恢复；
- 旧单租户数据目录明确拒绝，原目录和文件不被修改，服务与后台任务不启动；
- 新节点纳管后，未授予 grant 的任何租户（包括默认租户）均不可见、不可调度、不可建立终端；
- 缺少 active tenant、父资源归属或任务 tenant 的路径直接失败；
- 同名业务资源在双租户内独立创建，父子引用、路由、缓存和凭证不存在跨租户兜底。

### 阶段 4：角色、资源 grant 和平台特权

- 实现 `tenant_viewer`、`tenant_operator`、`tenant_admin`、`platform_admin` 的固定语义；插件角色只能作为租户内动作授权，不能扩大资源范围。
- 实现 Node/GPU 及平台级 Provider、Storage、Network、Kubernetes、Slurm、镜像仓库和拉取凭据的 grant 生命周期。
- 平台管理员跨租户读写只能走专用接口，必须有目标租户、访问原因、request ID 和审计；禁止通过普通接口附加 `tenant_id` 冒充跨租户能力。
- 门禁：角色变化、membership 停用、grant 撤销会使相关 session、缓存、确认卡和新操作立即失效；运行中实例按受控 drain 处理。

#### 阶段 4 设计契约（仅设计，不代表代码已实施）

**租户角色是固定的服务端权限集合：**

| 角色 | 允许范围 | 明确禁止 |
| --- | --- | --- |
| `tenant_viewer` | 查看当前租户可见资源、状态、日志摘要和审计摘要 | 创建、修改、删除、终端、成员、凭据、grant 和配额管理 |
| `tenant_operator` | 管理本租户模型、部署、批处理、评测和可用运行操作 | 成员、角色、凭据、grant、配额和平台事实管理 |
| `tenant_admin` | 管理本租户成员、角色、租户凭据、资源 grant、配额和租户内资源 | 自动访问其他租户；修改平台级节点、GPU、公共模板和平台凭据 |
| `platform_admin` | 通过平台专用接口管理租户、平台共享事实和跨租户运维 | 不能把跨租户能力隐式带入普通租户 API；每次跨租户访问都必须有目标和原因 |

角色判断顺序固定为：认证有效 → active tenant 有效 → membership 有效且版本匹配 → 路由动作允许 → 资源属于当前租户或有有效 grant → 资源状态允许动作。前端隐藏按钮、AI 模型输出、MCP 参数和插件自定义角色都不能跳过这条顺序。

**插件角色和核心角色分层：**

- 核心租户角色由 server 静态定义，插件角色只能授予当前租户内的附加动作，不能创建新的平台管理员或跨租户能力。
- 插件角色绑定必须包含 `tenant_id`、`user_id` 和 `membership_version`；租户切换、membership 停用或版本变化会使旧角色快照失效。
- 插件声明的 `access: role` 只决定动作授权，不决定数据范围；资源仍必须经过 tenant scope 和 grant 检查。
- 没有明确授予关系的动作默认拒绝；插件掉线、卸载或授权表损坏时只能收紧权限，不能恢复为所有租户可用。

**Grant 生命周期：**

1. 平台管理员创建或租户管理员在允许的租户范围内申请 grant；服务端核对资源类型、目标资源、允许动作、有效期和安全能力。
2. grant 创建、修改、暂停、撤销和到期都递增 `version`，并写入审计；调用方不能直接改变 `status`、`tenant_id` 或 `resource_id`。
3. 调度、文件访问、模型复制、部署启动/扩缩、终端、日志 tail、流重连和后台重试在实际执行前重新验证 grant version，不依赖创建时缓存。
4. grant 撤销阻止新操作；运行中实例进入受控 drain，平台管理员可以通过专用强制停止接口终止，并记录原因和影响范围。
5. 过期或撤销的 grant 不得因缓存、重试、旧 session、旧 WebSocket 或 agent 重连而恢复；恢复只能由新的显式 grant 完成。

**平台专用接口：**

- 平台管理员跨租户读写使用独立路由和 capability，不复用普通租户 API 的可选 `tenant_id` 参数。
- 管理员先用有效登录会话向 `POST /api/v1/platform/capabilities` 显式申请一次操作范围；服务端仅签发封闭动作表中的能力，最长五分钟，并受原会话的空闲和绝对期限限制。能力绑定原会话、操作者、active tenant、membership version、目标租户、动作和原因；调用专用接口时另带 `X-Aiseed-Platform-Capability`。每次调用仍复核原会话及 membership，租户切换、撤权、退出和到期后均失效。能力本身不能用于登录或作为普通 API Bearer；普通平台 token 不得申请或使用该能力。申请和执行分别审计，能力原文不落库、不进入审计。
- 首批动作表仅含租户目录读取、租户创建、指定租户状态变更、指定租户资源授权和指定租户审计读取；目录/创建的目标为平台目录（`target_tenant_id: 0`），其余动作必须绑定一个非零目标租户。该表不授权宿主终端、凭据明文或任意管理 API。
- 租户管理员只能在当前已有有效 grant 范围内收窄动作或撤销，不能自行添加平台资源、延长有效期、扩大动作或恢复已失效授权。节点创建和 SSH 纳管不自动授予当前租户权限；平台管理员经独立接口显式授权，授权与独立平台审计同事务提交。
- 每次请求必须提交目标租户、动作、访问原因和 request/correlation ID；服务端在执行前验证平台 capability，并在完成后写入 `AuditEvent`。
- 平台接口返回的数据必须保留目标租户范围，不能把跨租户结果写入普通租户缓存、session、助手会话或默认导出目录。
- 平台管理员查看宿主机终端、节点完整健康、SSH/Provider 凭据引用、全平台日志和审计时，必须使用对应的高风险 capability；普通 `platform_admin` 角色不能自动读取敏感明文。
- 不提供隐式 impersonation。需要模拟租户用户时必须生成独立的短时 capability，绑定目标 tenant、原操作者、原因、过期时间和审计链。

**授权失败和隐藏资源：**

- 资源不属于当前租户、grant 不存在或跨租户访问时，普通资源 API 返回 404，避免枚举资源存在性。
- 资源已经确认属于当前租户，但角色不足、grant 动作不足或状态不允许时，返回 403 或稳定 ProductError。
- 平台接口不得把普通租户的 404 转换为“资源存在但无权”，除非平台管理员接口本身有必要显示该诊断且已记录审计。

**阶段 4 验收负例：**

- 同一个用户在两个租户拥有不同角色时，切换租户后权限集合完全切换，不能合并；
- `tenant_viewer`、`tenant_operator` 和 `tenant_admin` 不能通过 API、MCP、助手或插件参数获得更高角色；
- grant 撤销或到期后，旧缓存、重试、流重连、agent 重连和后台任务都不能创建或访问新资源；
- 插件角色、平台 token 和普通 session 不能授予跨租户读写；
- 平台管理员跨租户访问缺少目标租户、原因或 capability 时被拒绝，并且不能落入普通租户审计范围；
- 平台强制停止、宿主机终端和敏感凭据引用均产生完整审计，审计中不包含凭据明文。

### 阶段 5：租户硬配额和 reservation

- 先落地租户级 cards、`gpu_memory`、deployments、instances 和 benchmark_gpus 等首期维度；明确 `reserved`、`running`、`releasing`、`released` 的状态转换。
- 所有创建、扩容、唤醒、评测、批处理和云租机入口复用同一事务 reservation；`reserved` 和 `running` 都计入硬配额。
- API key 的并发/RPM、用户子限制和容器 CPU/内存限制只能更严格，不能突破租户剩余额度。
- 门禁：并发创建、取消、超时、重启恢复、失败回滚和重复请求不会留下悬挂 reservation，也不会跨租户合并使用量。

#### 阶段 5 设计契约（仅设计，不代表代码已实施）

**首期配额维度固定为租户级：**

| 维度 | 计量事实 | 计入时机 |
| --- | --- | --- |
| `deployments` | 租户拥有的 deployment 数量 | 创建 reservation 后计入，删除完成后释放 |
| `instances` | 运行中和已预留的实例数量 | `reserved` 与 `running` 都计入 |
| `cards` | 计划使用的物理卡/切片数量 | 以调度计划和设备授予为准，不以客户端参数自报 |
| `gpu_memory_bytes` | 计划占用的 GPU 显存 | 使用启动快照中的实际分配，不能重复计算同一副本 |
| `benchmark_gpus` | 评测运行占用的 GPU 资源 | 评测准入时计入，结束/取消/失败后释放 |

配额策略本身属于租户事实，至少保存 limit、当前 usage、版本、更新时间和修改者。平台共享节点的总容量属于平台事实；租户可用容量必须经过 node/GPU grant、运行时能力和当前 reservation 过滤，不能把全平台容量直接当成租户可用额度。

**Reservation 状态机固定为：**

```text
reserved -> running -> releasing -> released
       \-> releasing -> released
       \-> released
```

- `reserved`：事务内已通过配额和资源准入，但实例、评测或任务尚未确认运行；计入硬配额。
- `running`：实际执行已确认；继续计入硬配额。
- `releasing`：删除、缩容、取消、失败或租户挂起后开始释放；仍保留原 owner 和 request ID，防止重复扣减。
- `released`：释放完成，只能保留审计和统计，不再参与当前 usage。

状态转换必须带稳定 reservation ID、tenant、owner kind/id、维度快照、资源事实版本和 request/correlation ID。重复转换返回原结果；不能把 `released` 重新变成 `running`，也不能用新的请求覆盖旧 reservation。

**原子准入规则：**

1. 在同一数据库事务中读取租户配额版本、当前 usage、有效 grant、节点/GPU 可用事实和待创建资源的计划快照。
2. 对每个维度执行 `usage + delta <= limit` 的条件更新；任一维度失败，整笔创建不写入 deployment、instance、benchmark 或后台任务。
3. 写入 reservation 后再发布事件；事务提交前不得让 controller、agent 或 worker 看到可执行的 desired state。
4. 运行时确认、失败、取消、超时和重启恢复都通过同一个释放用例，不能在 API、controller、agent 各自维护一套计数。
5. 读取容量未知、grant 过期或资源事实版本变化时，保留 reservation 但暂停执行并返回稳定原因；不能把未知当作无限容量，也不能偷偷换到未授权节点。

**创建、扩容和缩容：**

- 创建 deployment、增加副本、唤醒休眠实例和启动评测都申请新的 reservation；同一请求的多个资源必须在一笔事务中全成或全败。
- 缩容先将目标副本置为 releasing，确认实例和文件清理完成后再减少 usage；只修改 desired count 不能提前释放硬配额。
- 删除 deployment 只有在所有实例、文件传输、评测引用和后台任务完成释放后，才把 deployment 维度标记为 released；失败时保留 reservation 并可重试。
- API key、用户、助手配置和容器 CPU/内存限制可以设置更小的子限制，但永远不能增加租户剩余额度；多个 key 的 usage 不能因为同一 UserID 而跨租户合并。

**租户挂起、删除和恢复：**

- `suspended` 立即拒绝新的创建、扩容、唤醒、评测和外部推理请求；已运行实例按保留策略继续或进入受控 drain，不能绕过 reservation。
- `deleting` 禁止所有新 reservation，只允许释放既有 reservation、导出审计和受控恢复；物理删除必须等 usage 为零并经过保留期策略。
- 进程重启、数据库重开或 controller 重建时，扫描 `reserved`/`running`/`releasing`，按 owner 和资源事实恢复；无法证明仍在运行的 reservation 进入需要审查的 releasing，而不是直接清零。
- 恢复租户时只恢复已提交的配额策略和 reservation marker，不恢复已撤销 grant、已失效 session 或未知归属资源。

**阶段 5 验收负例：**

- 两个并发创建请求同时接近 limit 时，最多一个成功，不能出现 usage 超额或两个 reservation 都返回成功；
- agent 在 reservation 后离线、启动失败、响应丢失、请求取消或 server 重启时，usage 最终只释放一次；
- 缩容未完成物理清理前，配额仍被占用；重复删除、迟到回执和旧 reservation ID 不能误释放后来创建的资源；
- API key admission、容器 CPU/内存、用户子限制和评测队列都不能突破租户硬配额；
- grant 撤销、节点容量未知、租户挂起和资源版本变化不会被当作“可用容量不足后换租户”或静默换节点；
- 恢复或回滚后，租户 usage、reservation 状态、deployment/instance 数量和审计记录逐项一致，不能把缺少归属的资源计入默认租户。

### 阶段 6：业务域接入

- 依次接入 deployment/proxy、模型与存储、批处理、评测、AI 助手/MCP、终端、日志/指标/统计和导出。
- `served_name`、路由缓存和 `/v1/models` 按 `(tenant_id, served_name)` 解析；AI 助手配置和会话只读取当前租户，内部 deployment 选择不能跨租户。
- 节点终端只允许本租户拥有或获 grant 的 deployment/container；宿主机终端只属于平台管理员专用接口。
- 门禁：每个领域至少有列表、详情、创建、修改、删除、流式连接、后台任务和跨租户负例；没有完成一整个领域的读写闭环时不得宣称该领域已隔离。

#### 阶段 6 设计契约（仅设计，不代表代码已实施）

**Deployment 和网关。**

- `Deployment`、实例、副本、生命周期事件、服务令牌、路由表和请求记录都继承同一个 tenant；创建、扩容、缩容、休眠、唤醒、删除和节点变更先检查角色、grant 和 reservation。
- `served_name` 的唯一范围是 `(tenant_id, served_name)`；不同租户可以同名。`/serve/<name>/...`、`/v1/models`、`/v1/key`、Playground、批处理和 AI 助手候选必须先从认证凭证解析 tenant，再解析名称或 deployment ID。
- 路由缓存、负载均衡状态、忙时计数、请求重试和流连接必须带 tenant scope；同一 served name 在不同租户的缓存和连接不能复用。
- 普通推理 API key 只能调用绑定租户内的 deployment；限制型 key 的 deployment grant 必须全部属于同一租户。无 tenant 的匿名 open access 只允许单租户兼容模式。
- 服务名接管、部署替换和授权迁移只能在同一租户内执行；跨租户迁移必须经过独立、停止态、原子和可审计的迁移流程，首期不开放。

**模型、文件和存储。**

- 用户模型、模型文件、下载/复制任务、校验记录、挂载登记和物理删除意图按租户独占；公共 inference model、spec 和 runner 镜像属于平台共享只读目录。
- 共享存储只表示物理 backing 相同，不能让租户读取或删除其他租户的模型目录；共享使用必须经过 Storage grant、目录准入和文件身份复查。
- 文件上传、下载、模型传输、归档、扫描、删除、导出和临时分片都从 Principal 取得 tenant，路径不能由调用方直接拼接；重试和 agent 回执必须再次验证 tenant、grant、路径版本和操作 ID。
- 租户删除不能误删其他租户仍在使用的共享副本；删除前必须按租户和共享引用重新计算占用；无法判断归属的文件拒绝自动删除并记录稳定错误，不猜测 owner。

**批处理和评测。**

- `BatchFile`、`Batch`、输出/错误文件、`BenchmarkRun`、报告、数据集引用和导出都属于创建时的 tenant；任务不能因为同一用户、同一 deployment 或同一节点而跨租户合并。
- 评测冲突判断先按租户 reservation 和 grant 过滤，再判断 deployment、节点、GPU 和发压位置冲突；两个租户使用同一平台节点时不能共享同一个租户占用账本。
- 队列、执行器、重启恢复、取消、超时和凭据失效都持久化 tenant；worker 恢复任务时不能把缺失上下文的任务放入默认租户。
- CSV、JSON、报告页面、监控摘要和 API 导出只包含当前 tenant 的记录；平台管理员跨租户汇总使用单独接口并记录原因。

**AI 助手和 MCP。**

- 助手配置、会话、消息、附件、工具权限、确认卡、外部集成密钥、内部 deployment 选择和用量统计属于 tenant；平台模板不携带租户密钥、会话或业务 deployment。
- 助手请求、`change_api`、MCP 工具和内部 `InternalChat` 从 Principal 取得 tenant，不能通过 `model_id`、工具参数、prompt 或 `tenant_id` 参数切换租户。
- 内部推理服务候选只展示当前 tenant 可见且有 `openai.chat` 能力的 deployment；调用前重新验证 membership、角色、deployment 状态、grant 和路由策略。
- 确认卡绑定 user、tenant、membership version、资源范围和过期时间；切换租户、membership 变化、grant 撤销和租户挂起都会使旧卡失效，不能重放到新租户。
- MCP 默认只读；平台 token 只带单一 tenant scope。平台管理员跨租户工具必须是独立 capability 和专用接口，不能在普通工具中增加目标租户参数。

**终端和运行时操作。**

- 租户用户只能访问本租户拥有或获 grant 的 deployment/container terminal；不能访问宿主机、其他租户容器、进程、设备、挂载目录或 agent 控制面。
- terminal session、PTY 帧、日志 tail、容器 exec、model/image stream 和取消控制帧建立时绑定 tenant，重连和每次高风险操作再次验证 membership、grant、实例状态和 session version。
- 宿主机终端、节点恢复、SSH、agent 重装、运行时设备授予和平台强制停止只属于平台管理员专用接口，并要求访问原因和审计。
- 运行时只执行 server 根据已验证 tenant、deployment、grant 和 reservation 生成的设备授予；agent、CLI、助手和 MCP 不能自行指定租户或设备。

**日志、指标、统计和导出。**

- Deployment 日志、请求记录、用量、评测统计、助手用量和应用日志都带 tenant 维度；节点健康、驱动版本和公共模板版本属于平台事实，但查询结果仍按权限裁剪。
- VictoriaLogs、VictoriaMetrics、`ux.db`、`stats.db`、内存缓存、SSE 和 WebSocket 查询必须从 Principal 获取 tenant；查询参数不能扩大范围。
- 低基数指标可以使用受控 tenant ID/枚举；tenant slug、用户输入、资源 ID 和敏感内容放在受控详情或审计中，不直接成为无限基数标签。
- 导出任务、下载链接、临时文件和归档包保存 tenant、创建者、过期时间和完整性校验；租户切换或权限撤销后旧下载不能继续读取其他租户数据。

**阶段 6 验收负例：**

- 两个租户使用同名 deployment、served name、模型文件和助手配置时，网关、列表、候选、日志、统计和导出完全隔离；
- 通过 URL 编码差异、父资源 ID、旧缓存、迟到响应、SSE/WebSocket 重连、工具参数或 `model_id` 不能切换租户；
- 删除 deployment、撤销 grant、停止实例、租户挂起或 membership 变化后，批处理、评测、助手、终端和后台任务都按稳定错误处理，不静默切换到另一个租户资源；
- 共享节点、共享存储和公共镜像可以被多个租户使用，但不能让租户读取平台凭据或其他租户运行数据；
- 平台管理员的跨租户查询、导出、终端和强制操作均使用专用接口，普通租户 API、助手和 MCP 无法通过参数获得相同结果。

### 阶段 7：审计和可观测性

- 落地追加式 `AuditEvent`，覆盖登录、切换、成员、grant、配额、凭证、资源写操作、跨租户平台操作和审计导出。
- VictoriaMetrics、VictoriaLogs、`ux.db`、`stats.db`、SSE 和后台日志按租户传播上下文；指标只使用受控低基数标签，敏感明文不进审计和日志。
- 门禁：租户只能查询本租户审计和业务观测；平台审计管理员的全平台查询必须可审计，缓存和导出不能漏租户。

#### 阶段 7 设计契约（仅设计，不代表代码已实施）

**`AuditEvent` 是唯一业务审计事实：**

```text
id, occurred_at, actor_type, actor_id,
tenant_id, target_tenant_id,
resource_type, resource_id, action,
result_code, request_id, correlation_id,
reason, parameters, previous_hash, event_hash,
retention_class, created_at
```

- `tenant_id` 表示事件所属业务租户；平台管理员跨租户操作必须同时记录 `target_tenant_id` 和原操作者身份。
- `actor_type` 区分 local user、platform capability、service worker、agent 和 system job；不能只保存一个模糊的用户字符串。
- `parameters` 只能保存具名、脱敏、低敏感度参数；不允许写入密码、token、Provider key、SSH 私钥、完整 prompt、文件内容、Authorization header 或 query secret。
- `result_code` 使用稳定错误码或成功码，不保存依赖英文散文的控制逻辑；需要诊断时通过 request/correlation ID 关联受控日志。
- 业务代码只能追加事件，不能修改或删除既有事件；更正错误通过追加一条更正/撤销事件完成。

**写入和完整性：**

- 业务事务提交后发布审计事件；涉及资源归属、成员、grant、配额、凭证和跨租户访问的操作，如果审计写入失败，业务提交必须按该操作的风险等级回滚或进入明确的待审计失败状态，不能静默成功。
- 每个审计分区按稳定顺序保存 `previous_hash` 和 `event_hash`；导出时包含起止 hash、事件数量、分区版本和签名/校验信息。
- 审计读取、导出、保留期清理和完整性校验本身也写审计；清理任务只能删除已过保留期且已生成清理事件的记录。
- 进程重启、数据库恢复和分区轮换后，服务端必须能检测断链、重复 ID、时间倒退和签名不匹配，并把异常标记为审计完整性事件。

**租户查询和平台审计：**

- 普通租户只能查询本租户事件；查询条件、分页游标、缓存键和导出任务都绑定 tenant，不能只按裸 resource ID 或 request ID 查询。
- 平台审计管理员可以通过专用接口查看跨租户事件，但必须提交目标租户、时间范围、访问原因和 request ID；聚合结果不能写入普通租户缓存或普通租户导出目录。
- 平台管理员访问平台事实（节点健康、驱动版本、公共模板）与访问租户业务数据使用不同的审计 action，不能用一个“平台查看”动作掩盖实际范围。
- 审计界面和 API 对普通租户隐藏其他租户的事件数量、资源名称、错误差异和导出状态，避免通过分页或统计枚举租户存在性。

**日志、指标和请求关联：**

- 每个入口请求、后台任务、agent RPC、SSE/WebSocket、文件流和跨租户平台操作都携带 `request_id` 和 `correlation_id`；任务重试保留原 correlation，并生成新的 attempt ID。
- 业务日志至少携带 tenant scope、actor type、resource type/id、result code 和采样信息；没有可靠租户上下文时使用显式 `tenant_unknown`，不能猜测或写默认租户。
- VictoriaLogs 负责日志事实，VictoriaMetrics 负责指标事实；两者的查询 API 都从 Principal 获取租户范围，查询参数不能覆盖。
- 指标只使用受控低基数标签（例如 tenant 内部 ID、状态枚举、资源类型和错误码）；tenant slug、用户输入、完整资源 ID 和敏感值进入日志/审计详情而非指标标签。
- 观测缓存、聚合快照和告警规则保存来源版本、tenant scope 和过期时间；跨租户聚合必须经过平台 capability，并明确统计分母和范围。

**保留和导出：**

- 审计保留策略由平台配置，但不同事件类型可以使用不同 `retention_class`；策略变化本身写审计，不能通过租户 API 缩短平台强制保留期。
- 租户导出只包含该租户事件和经过脱敏的业务观测；平台导出必须使用专用接口、加密包、过期时间和完整性清单。
- 租户删除、挂起、恢复和资源迁移不能直接删除历史审计；必须保留最小必要事件、目标租户和迁移/清理原因。
- 导出链接、临时文件和归档包绑定 tenant、创建者、expires_at 和一次性访问令牌；撤销 membership 或过期后访问立即失效。

**阶段 7 验收负例：**

- 业务事务成功但审计写入失败时，按风险等级回滚或进入可见失败状态，不能出现无审计的成员、grant、配额或跨租户操作；
- 断开 hash 链、篡改事件、重复事件 ID、时间倒退和错误签名都能被完整性检查发现并记录；
- 普通租户不能通过 request ID、分页总数、聚合指标、日志查询或导出状态推断其他租户资源；
- 日志、指标、审计和错误响应中不出现密码、token、Provider key、SSH 私钥、完整 prompt、文件内容和 URL secret；
- 平台管理员跨租户查询、导出、审计清理和完整性修复均带目标租户、原因、request ID 和独立审计事件；
- server 重启、worker 重建、Victoria 存储短暂不可用和导出重试不会丢失 tenant context 或把记录写入默认租户。

### 阶段 8：双租户端到端验收

- 建立至少两个互不信任租户，使用同名 deployment、served name、模型、文件和 API key，验证读隔离、写隔离、配额隔离、节点 grant、终端、流、缓存、统计和导出。
- 覆盖会话失效、租户切换、membership 变化、grant 撤销、租户挂起、后台重试、server 重启、迁移回滚和平台管理员跨租户接口。
- 浏览器、API、Go、L2/L3 和必要的 Linux 生产环境验证必须引用真实请求、持久化结果、agent 执行和清理证据；单元测试不能替代跨租户端到端证明。
- 阶段完成条件：阶段 1 的身份、租户切换和隔离回归门禁通过，未实现项和未执行项在 ADR/验收报告中明确列出，才允许进入阶段 2；所有首期范围门禁通过后才可改为“已实施”。

#### 阶段 8 验收矩阵（仅设计，不代表已执行）

| 场景 | 租户 A 断言 | 租户 B 断言 | 平台管理员断言 |
| --- | --- | --- | --- |
| 登录与切换 | 只能看到自己的 membership、资源和租户级能力；切换后旧 session 失效 | 同上，不能复用 A 的 session 或缓存 | 可通过专用接口查看 membership，但每次跨租户访问有原因和审计 |
| 同名 deployment/served name | 可看到并调用 A 的同名服务 | 可看到并调用 B 的同名服务 | 可分别查询 A/B，不能把两者合并成普通租户视图 |
| 模型、文件和存储 | 只能读取、修改和删除 A 的模型及 grant 资源 | 只能读取、修改和删除 B 的模型及 grant 资源 | 可按专用接口审查共享 backing，不得泄露租户凭据 |
| 节点/GPU grant | 只能调度已授权节点/GPU，撤销后新操作拒绝 | 与 A 的授权集合独立 | 可管理 grant 和平台节点，但使用专用 capability |
| 配额与 reservation | A 的 usage、limit 和 reservation 独立计算 | B 的 usage、limit 和 reservation 独立计算 | 可查看跨租户聚合，但不能通过普通租户 API 修改 |
| 批处理与评测 | 队列、报告、导出和取消只影响 A | 只影响 B | 可通过平台审计接口查看范围和原因 |
| AI 助手/MCP | 配置、会话、密钥和内部 deployment 只属于 A | 只属于 B | 模板可共享，租户密钥和会话不可见 |
| 终端和流 | 只能访问 A 的 deployment/container、日志和流 | 只能访问 B 的资源 | 宿主机终端和强制停止必须专用接口并审计 |
| 失效与恢复 | membership、grant、租户挂起、重启和缓存失效后不越权 | 同上 | 匹配多租户版本的恢复保留归属与审计证据 |

验收必须同时收集 API wire JSON、数据库独立读取、真实 server/agent 执行、浏览器请求账本、日志/指标查询、导出内容和资源清理证据。单元测试、前端 RTL 或“返回 403”单项结果不能替代读隔离、写隔离、配额隔离和后台任务隔离的组合证明。

## 确认门禁

## 实施进度与后续计划

### 2026-12-28 夜间推进（S1–S8）与阶段 8 验收证据

2026-12-27 夜间至 12-28 凌晨在分支 `adr-0103-tenant-governance`（基线 `0e3054c`）完成首期 S1–S8 的提交、门禁与 Linux 云主机验收执行；**状态仍为实施中**（阶段 8 矩阵未覆盖格见本节末尾）。

- 提交（按序）：`10d5f68c`（S1 租户身份/角色/平台能力/路由门禁/黄金清单与 apidocs 重生成）、`7f63c2d5`（S2 管理路由授权收口与负例）、`ab913b06`（S3 旧迁移守卫）、`c8932cb7`（S4 配额 reservation 故障注入与并发）、`1ae7bf3d`（S5 provider 连接测试流绑定会话撤销即取消）、`8327965c`（S6 租户审计导出/保留清理/链锚点与完整性）、`613045e1`（S7 前端租户角色只读态、切换防抖与只读 UI 门控）、`9fb97528`（antd 站点预算）、`f3b7426d`/`2bb9da21`（升级按钮与重连按钮测试、`NODE_INSTALL_COMMAND_UNAVAILABLE` 命令弹窗说明）。
- 本地静态门禁（`2bb9da21` 工作树）：`check_architecture.sh` EXIT=0（1 waived / 11 slack warnings）；`check_source_hygiene.sh`、`apiconv`、`changerecord`、`make i18n-check`、`make check-tagged-build`、`make test-extapi`、`make test-pluginsdk` 均 EXIT=0；`ui_copy_audit` inlinehelp 95 / commonkeys 590；`ui_antd_inventory --check` 无文件增长；`tsc --noEmit` 通过。
- 云主机（4 vCPU / 3.7 GiB，Linux amd64，Chrome 159.0.8154.112）：UI 四片全绿（shard1 1303/0、shard2 复跑 1325/0、shard3 1181/0、shard4 1166/0；shard2 首跑 1320/1 的 `deepmergeSecurity` bundler 临时目录 ENOENT 为高负载 flaky，单文件复跑 6/6）；`-race`：auth PASS 1.35s、store PASS 3120.5s（首轮 40m 包级超时且无 DATA RACE，改 90m 完整通过）、api 定向 `-run 'Tenant|Audit|Route|PlatformLimit|Settings|RouteImpact|AIReader|Grant|Quota|ProviderTest|Metric|Session|Role'` PASS 844.9s，api 全包 `-race` 在本机 40m、云主机 40m 与 90m 共三次包级超时（已完成部分 0 DATA RACE、0 用例失败，记为未完成项）；`make test-l2` 三片 EXIT=0（21/21/32 PASS，412.8/504.1/420.8s）；`AISEED_TEST_STRICT=1 make test-l3` 中 `internal/agent/engine`（161.7s）与 `test/l3`（232.9s）PASS，`internal/agent/runtime/docker` 唯一失败为要求专属 `aiseed-e2e` daemon 的门槛用例，改用独立 `dockerd`（`unix:///tmp/aiseed-e2e.sock`，独立 data-root/exec-root，验证后已停止清理）复跑该用例 PASS 2.12s。
- 阶段 8 浏览器证据（`source_sha 2bb9da21`，二进制 `a93b10d0…`，`make ui && make server`）：`test/e2e/tenant_switch_boundary.py`（`run_id 20261227t202622z-ab2ad8c1`）PASS，覆盖三 tab 切换、旧 cookie 拒绝、模型/配置/API key 隔离、配额与 grant 管理、身份邀请与本地账号、viewer 只读断言、清理；`--case assistant --locale en`（`20261227t202708z-355a9cb7`）PASS，覆盖草稿清空、他租户会话隐藏、请求无历史、旧 cookie 401、上游凭据隔离与切换中止。归档：`reviews/acceptance-2026-12-28/README.md`、两份 `report.json` 与 `logs/`。
- 未覆盖与阻塞：阶段 8 矩阵中 deployment/benchmark/storage 同名隔离、跨租户 terminal/proxy、SSE/WS 浏览器级撤权、硬配额并发 HTTP 压测（`TestSchedulingActivityAtFleetScale` 性能预算未在空闲 Linux 复核）、真实重启中任务矩阵、浏览器级审计导出下载与观测查询均未逐格留证；完整 `go test ./...` 与 api 全包 `-race` 未在超时内完成；L3 整条 make 因默认 daemon 上门槛用例返回 2（用例级已通过）。因此本 ADR 状态保持「实施中」。

### 2026-12-26 接续快照

仍按安全评审、配额与异步、后台及长连接、ADR 0106、租户 UI、完整门禁六步顺序推进，首期尚未验收完成。

- 安全评审补充了短期平台 capability、租户 grant 只能收窄、平台授权与双审计同事务、创建平台资源不自动授权，以及管理页面的服务端权限描述。平台租户创建及状态变更也已纳入双审计事务，审计失败须回滚租户、membership 和 session 变更。
- 已用负例复现并修复 Kubernetes/Slurm 的撤销、删除及凭据读取越权；只读/使用 grant 不再返回纳管命令或允许获取 manifest/setup。apply/remove、编辑及节点池修改要求 manage；数据库写入口还须在事务内复核有效授权，不能仅依赖 handler 之前的读取。
- 最新已完成的定向回归 `cluster-credentials-green` 退出 0（API 63.694 秒、Store 10.131 秒）。后续编辑事务复核和增强故障注入测试仍在进行，这一结果不能代表最新全部工作树通过。
- 租户管理 UI 与平台 client 的定向 RTL 为 10/10、0 skip，TypeScript/生产构建通过；这些结果不替代真实浏览器 E2E。
- 最近完整 `make test` 失败于生产 controller 误调用仅在测试文件定义的方法。定义已迁入生产文件且生产 build 通过；最新完整源码仍需重新执行 Make 门禁。以下 12 月 25 日的预算、L2/L3 与本地环境记录只描述当时版本，不是当前工作树的验收结果。

待完成：安全评审剩余路由及平台能力边界、配额异步生命周期、流式撤权与后台 tenant context、ADR 0106 生命周期矩阵、双租户真实浏览器验收，以及最新源码的完整 Make/race/vet/L2/L3/规模门禁。只在隔离的 Linux 测试目录验证，不在现有服务上覆盖部署。

### 2026-12-25 实施记录

本节只记录实施状态，不扩大本 ADR 的产品范围。当前工作树不代表已经完成首期交付；完成判定仍以阶段 8 的端到端验收证据为准。

### 已完成或基本完成

- 租户、membership、角色字段、租户状态、membership version 和新安装初始化基础。
- 登录会话、active tenant、租户列表和显式切换接口；切换会创建新会话并撤销源会话。
- Deployment、Instance、Model、ModelFile、Batch、Benchmark、API key、Platform token、AI 配置的主要租户范围读写。
- Node、GPU、Storage、Provider、Kubernetes、Slurm 的部分租户 grant 和范围读取。
- 模型缓存、存储扫描、模型导入、调度活动和部分 stats.db 数据的租户过滤。
- Deployment、Benchmark、云资源租约的部分租户 quota reservation 和超额拒绝。
- 部署普通扩缩容和多机 replica 列表更新现在在同一事务内重算并校验租户 reservation；评测任务的 queued/pending、running、terminal、取消、删除和 server 重启失败路径统一执行 reservation 的保留、晋级与释放。
- AI 助手的租户范围查询、租户错误码以及部分审计事件。
- 认证主体现在同时保留平台角色和当前租户角色；租户角色层级判断已建立，但尚未覆盖全部路由。
- 租户管理员成员管理 API：列出、添加、角色/状态修改；角色或状态变化会递增 membership version 并撤销该用户当前租户 session。
- 平台管理员租户管理 API：创建、列出和挂起/恢复租户，均写入租户审计事件。
- 租户管理员硬配额 API：读取 usage、更新 dimension limit；资源 grant API：列出、授予、撤销节点/GPU/存储等平台资源权限。
- API key 管理路由已改为要求当前租户 `tenant_admin`；平台账号 `admin` 不再凭平台角色隐式绕过租户凭证边界，并有 `tenant_operator` 403 负例测试。
- 新增成员、租户、配额和 grant 的 API wire 契约测试，并重新生成 AI 助手 API 参考文档。
- ZStack GPU lease 的重启恢复会按 lease 的 `tenant_id` 补建或释放 `cloud_lease` quota reservation，避免 `reserve_pending`/`release_pending` 异步恢复造成跨租户配额泄漏；对应 resourceclaim 回归测试已通过。
- 模型 cache copy retry 的 `ModelPreparation`/controller 入口现在显式携带 `tenant_id`，重试前使用 `ModelFileAtForTenant` 读取目标文件；API、app 适配层和 controller 测试均覆盖租户参数传播。
- 模型下载取消和 Playground 模型目录改为按当前租户读取 `ModelFile`、Deployment 和 Model；后台调用必须携带资源所属租户，缺少 tenant context 时失败关闭，不保留全局读取兼容路径。
- 推理模板的 weight-models 与 weight-source probe 现在按当前租户筛选模型 source-id；同一公开仓库在不同租户注册的模型不会互相出现在复用候选中，并新增 Store 跨租户负例测试。
- 部署候选池、健康检查、扩缩容、单元建议、部署编辑和 benchmark tokenizer 的关联模型读取改为复用请求租户范围；模型批量 filter 不再从全局模型表选择资源。
- AI 助手候选、storage model-file 详情和 deployment draft 的关联读取统一使用租户上下文；cache copy retry、controller 和 worker 入口均显式传播所属租户，缺少租户范围时拒绝执行。
- UI 已增加租户管理入口 `/tenant`，提供当前租户成员/角色/状态、硬配额、资源 grant 管理，并在具备平台管理员权限时显示租户状态列表；顶部租户切换仍由独立 `TenantSwitcher` 负责。
- 实例和部署历史事件接口在读取时间线前校验当前租户归属；跨租户的 `/instances/{uuid}/events` 与 `/deployments/{id}/events` 返回 not found，并有双租户负例测试。
- 管理面 SSE `/events` 在转发资源变更前按当前租户过滤 deployment、instance、model、benchmark、provider、AI、storage 等事件；不存在的历史/测试事件不阻断旧客户端，未知租户资源主题默认丢弃。
- VictoriaLogs 查询接口（search/context/histogram/groups）已按当前租户的实例 UUID 有界 allow-list 过滤；租户只能查询实例日志，node/agent/server 平台日志被拒绝，跨租户实例按 404 处理，实例范围超过上限返回稳定错误码。日志查询的参数校验先于租户范围解析，非法过滤仍返回 400。
- 节点事件 SSE 已按当前租户有效 `read` grant 过滤，未授权节点不会通过事件流泄露 UUID；日志与事件的租户夹具已补齐真实 deployment/instance/grant 归属。
- 批处理列表的“查看本租户全部用户任务”改由当前 membership 的 `tenant_admin` 决定；平台账号 `User.Role == admin` 在普通租户 API 中不再隐式获得全租户批处理可见性，并有平台管理员但租户 viewer 的负例测试。
- Playground 服务器自有评测标记改由当前 tenant 的 `tenant_operator` 以上角色决定；平台优先级类别的命名仍保留平台管理员门禁，因为它修改的是全平台调度策略。
- 用户发起的模型跨存储复制新增 `CopyForTenant` 入口，控制器对 Model、Storage 和 ModelFile 使用租户范围读取；缺少 Storage grant 时在 worker 执行前拒绝，避免复制重试通过裸 ID 回到全局 Store。
- Web terminal 已拆分 host/container 边界：host shell 继续要求平台管理员；container terminal 由当前租户 `tenant_operator` 以上、节点 `terminal` grant 和实例归属共同授权，WebSocket 重校验沿用相同边界。
- 租户错误码已登记 en/zh 文案；UI 的租户错误和导航使用 `tenant` 命名空间，i18n 检查通过。
- Controller 的 Deployment reconcile、部署启动、滚动更新、故障转移、模型同步和 pool 读取现在优先通过 Deployment/Model 的 TenantID 解析模型及 ModelFile，避免后台 worker 通过裸 ID 读取其他租户数据。
- 实例重启/休眠/唤醒路由已要求 `tenant_operator`；Provider 凭据增删改和连接测试要求 `tenant_admin`，Provider 同步及租机实例生命周期要求 `tenant_operator`，平台角色不会绕过当前租户 membership。
- 模型 presence 快速刷新接口新增租户范围批量读取，只返回当前租户拥有的模型以及拥有 read grant 的 storage/node 文件位置；模型删除预览同样按租户过滤关联 Deployment。
- 平台租户目录、租户创建/状态变更和按目标租户的全平台审计读取现在要求显式访问原因，携带 request/correlation ID，并在成功后写入独立的 `platform.*` 审计事件；全平台审计读取必须指定 `target_tenant_id`，不会默认返回所有租户事件。

### 当前正在实施

阶段 1 已完成基础实现，阶段 2 的路由门禁和主要后台读取已完成：`TenantRole` 已接入认证主体，Deployment、Model、Benchmark、Batch、AI 配置写路由已接入 tenant role middleware；租户成员/租户/配额/grant 管理 API 已接通；AI 助手影响分类、GET 读取拒绝清单和平台限制清单已覆盖新增租户管理路由；受影响的旧 API 测试夹具已明确使用 `tenant_operator`。ZStack GPU lease 的异步 reservation 恢复也已按租户归属闭环。平台级节点、集群和 Storage 管理仍保留平台管理员门禁。API 关联读取、日志/SSE 首轮隔离和首版租户管理 UI 已完成，继续核对下载/复制、controller、WebSocket、terminal、MCP 的后台 tenant context，并补齐页面交互负例。

### 尚未完成

- 普通本地账号已支持租户内创建、按租户标识登录、按稳定 `User.ID` 自助改密、指定租户重置密码，以及通过显式邀请加入另一个租户。账号、首个 membership 和创建审计使用同一事务。成员停用、锁定和恢复只作用于单个租户的 membership；平台管理员可通过绑定登录命名空间的显式能力和审计入口管理普通本地账号的登录状态。账号状态变化会撤销所有租户中的旧会话和管理令牌，恢复不复活旧凭证；保护各租户的最后一名有效管理员与默认租户的本地恢复管理员。完整浏览器验收仍待完成。
1. 完成剩余 tenant viewer/operator/admin 的服务端授权矩阵审计；Deployment、Model、Batch、AI、Provider、Instance 的主要写入口已改为当前 membership role，仍需继续核对少数平台运维路由。
2. 为已接通的租户、成员、角色、grant、quota 和平台租户接口补齐跨租户访问原因、platform capability 和完整负例矩阵。
3. 完成配额所有异步、扩缩容、失败回滚、重启恢复和 reservation 释放路径；Deployment 扩缩容、Benchmark 生命周期和 ZStack GPU lease 已闭环，模型存储、批处理及其他后台任务仍需逐项核对。
4. 审计 controller、下载/复制重试、WebSocket、terminal、MCP、AI 助手和历史读取的 tenant context 传播；日志查询和 SSE 首轮门禁已完成，仍需补齐其余流式和后台边界。
5. 完成前端租户状态、租户切换、切换后的缓存清理和资源刷新验收；租户、成员、角色、grant、quota 管理页面已实现首版，仍需浏览器验证和权限态细化。
6. 完成双租户 API/UI 负例矩阵，并在 Linux 云主机执行 L2/L3、浏览器和端到端验收。

### 当前验收阻塞

- 定向租户、日志、事件、Storage、AI、app 真实日志存储测试均已通过；完整 `make test` 仍被既有架构预算超限（UI antd 文件、store DB accessor、API fanout/import、超长文件）拦截，不能通过放宽门禁解决。
- `TestSchedulingActivityAtFleetScale` 的缓存 p95 在本机负载下多次超过 200µs 预算（约 209–396µs），需在 Linux 环境复核是否为环境波动。
- `go test ./...` 在 macOS 上仍有缺少 dGPU/udocker 原生资产、挂载/电源/PTY、shell 和平台事实的失败；这些需要 Linux 矩阵确认，不能视为租户逻辑失败。
- 旧云主机已确认 Docker 29.5.2、Chromium、Node/npm 和 Go 1.27.5 linux/amd64 可用；L2 已完成真实执行，L3 已执行但被 cgroup 权限失败阻塞，不能记为通过。浏览器 smoke 尚未执行；本地 macOS 的 tsx 全量 UI 运行仍受 pipe `EPERM` 影响，租户相关 UI 定向用例 37/37 通过。阶段 8 仍未完成。

### 后续开发顺序

角色授权基础 → 租户管理 API → 配额与异步闭环 → 流式/后台边界审计 → 前端租户体验 → 双租户和 Linux/L2/L3 验收。

- 第 1–8 项的实现、测试与未执行验收已经给用户可审查的结果。
- 用户已逐条确认本 ADR 的设计选择；本 ADR 从提议中改为已接受。
- 用户已授权实施；完成判定仍以各项实际验收证据为准，不以代码存在或计划编号代替。

## 验收要求

两个互不信任租户对同名资源、枚举 ID、失效会话、缓存、流式连接、文件、统计和导出进行交叉访问，证明不会读到或修改对方数据；平台管理员的特权访问单独测试。读隔离、写隔离和资源配额是不同断言，不能相互替代。

