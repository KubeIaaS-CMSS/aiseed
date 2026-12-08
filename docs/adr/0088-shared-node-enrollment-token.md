# ADR 0088: 共享注册令牌让普通节点复用一条安装命令

日期：2026-12-07 · 状态：已接受（2026-12-07 修订：按多租户 + cluster 终态重述，当前实现是第一阶段；2026-12-08 修订：克隆身份检测、固件 UUID 例外条款、安装启动后校验）
关联：沿用 [ADR 0051](0051-agent-launch-configuration-file.md) 的 `<state>/aiseed-agent.conf` 作为连接配置唯一落点；与 [ADR 0052](0052-kubernetes-nodes.md) 的 Kubernetes 集群接入令牌和 [ADR 0075](0075-slurm-allocates-node-cards.md) 的 Slurm 集群条目共用下面定义的通用 Cluster 实体；节点身份的判定仍遵守 [ADR 0074](0074-node-connection-state-from-sessions.md)；错误响应推广 [ADR 0067](0067-runtime-outcomes-as-codes.md) 的 ProductError；按用户归属的先例见 [ADR 0073](0073-personal-inference-keys-and-batch-ownership.md)；server 不自报对外地址，命令里的 `--server` 由持有地址的一方给出（[ADR 0025](0025-server-holds-no-external-address.md)）。

## 背景

普通节点走 `POST /api/v1/nodes`：server 先建 connecting 节点并铸造该节点专属 token，再把 token 嵌进 `install_command`。于是每加一台机器都要回控制台复制一条**不同**的命令；批量上架时这条命令成了最易贴错的一环。

Kubernetes 集群已经用一套集群级接入令牌让 DaemonSet 里的每个 agent 自注册（`POST /kube/enroll`），Slurm 也有 `/slurm/enroll`；GPUStack 的 worker 是同一思路：服务端持有一个共享注册凭证，worker 首次启动用它换自己的凭据。三者共同点是**注册凭证与连接身份分开**。本决策把这一形态带给普通 `agent_dial` 节点。

但节点的终态不是"一堆无归属的机器"，而是**分属不同租户、不同 cluster**。当前实现（settings 里的全局单例令牌、全局 UUID 幂等、节点无归属字段）只是第一阶段：它解决了"一条命令加多台"，却把令牌的作用域留成了全局——一个令牌能给任意节点池加机器。终态必须把令牌、节点身份和授权都收敛到 cluster 边界内，否则租户隔离从根上破防。本次修订把终态骨架定为决策，第一阶段作为它的单集群退化形态保留。

## 范围与非目标

包含：

- 普通 `agent_dial` 节点的批量注册：管理员生成一次共享注册令牌、得到一条通用安装命令，agent 首次启动自行换取 node token。
- 通用 `cluster` 实体及其与节点、注册令牌、K8s/Slurm 条目、租户预留字段的关系。
- 注册令牌、节点幂等键与授权的作用域收敛到 cluster。

不包含（本阶段不实现，但终态设计不得与其冲突）：

- **租户实体与成员体系**：本阶段只在 cluster 上留 `owner_user_id`，不建 tenant / membership 表，不改 `User` 的 `admin|user` 角色。
- Kubernetes DaemonSet 注册路径，继续用 `POST /api/v1/kube/enroll`；Slurm 计算节点继续用 `POST /api/v1/slurm/enroll`。两者在终态下把 cluster 归属切到通用 Cluster 实体，但各自的注册协议与幂等键不变。
- SSH 向导、离线包与逐节点 `POST /api/v1/nodes` 路径。
- `server_dial` 节点：它没有 server 地址，不能自注册；server 主动连接 agent 的监听、握手、session 判定与升级推送链路均不改变。它在终态下同样归属某个 cluster，但令牌语义仍是逐节点专属。
- **按固件 UUID 反查节点**（UUID 未命中时以固件找回身份）：见决策 5 例外的适用边界，明确不做。
- Prometheus 与告警能力。

## 与 GPUStack 的对应

| GPUStack | 本决策（终态） | 说明 |
|---|---|---|
| worker `--token`（cluster-scoped SYSTEM 凭证） | 共享注册令牌，绑定 cluster | 令牌即 scope：server 从令牌反查 cluster，节点自动归属；泄露只影响该 cluster |
| worker UUID / 本地身份 | `node-enroll.json` 里的 `node_uuid` | 身份由 worker/agent 侧生成；幂等键是 `(cluster_id, node_uuid)` |
| 服务端分配 `worker_uuid`、忽略客户端上报 | 客户端生成 UUID、服务端信任 | **本质差异**：GPUStack 把身份当 server 资产，我们把身份当 agent 资产（零侵入约束下的选择） |
| 按 `external_id`/`worker_uuid`/name 重注册并复用记录、回传新凭据 | 命中 `(cluster_id, node_uuid)` 后仅当 `host_system_uuid` 证明物理同机才回凭据，否则 409 不回凭据 | **本质差异**：GPUStack 的 name+existence-check 标签是 worker 的自我声明；我们的机器证明（固件 UUID）不在任何 UI/API 可见集合内，共享令牌换不走别人的节点 |
| worker 名强制唯一、冲突自动加 `-1` | 节点名允许重复，标识一律用 UUID | 批量装机同名主机是常态，按显示名拒绝注册会违背本决策目标 |
| 注册响应下发 `worker_config` | 无配置下发，agent 用本地 `aiseed-agent.conf` | 配置一直走本地 agentconf（ADR 0051），终态不改 |
| 参数 `--token` 传给安装脚本 | 环境变量 `AISEED_NODE_ENROLL_TOKEN` 传给管道右侧 `sh` | 参数会进 `ps`；环境变量形式更安全 |
| 注册凭证走标准认证层（SYSTEM principal + cluster scope） | 专用受限凭证，只能调 `POST /api/v1/nodes/enroll` | 我们不用 bootstrap 令牌开放通用 API；终态用 cluster scope 收紧管理接口，但注册面保持单一用途 |
| token 长期稳定，文档中无轮换流程 | 可按 cluster 轮换/吊销 | 轮换只影响该 cluster 中尚未持有效 node token 的 agent |

这是借鉴机制，不是照搬 GPUStack 的 API 或数据模型；上面标为"本质差异"的三行是按本项目零侵入约束与凭据边界要求主动选择的，不是尚未追平的能力差距。

## 决策

### 一、终态骨架

**1. 通用 Cluster 实体是节点归属的唯一载体。**

- 新建 `clusters` 表：`id`、`uuid`（对外标识）、`name`、`type`（`normal` / `kubernetes` / `slurm`）、`owner_user_id`、时间戳。
- `kube_clusters` 与 `slurm_clusters` 退化为 cluster 的**配置子表**，各带 `cluster_id` 外键；K8s 的 namespace / ClusterUID / 镜像来源，Slurm 的调度配置仍留在子表。
- `nodes` 增加 `cluster_id` 外键；节点归属只由它判定。`kube_cluster_id` / `slurm_cluster_id` 在迁移期保留为Dual-write 的冗余列，待所有读取点切换后删除；迁移期两者必须一致，不一致时以 `cluster_id` 为准并记错误日志。
- 节点创建路径（普通注册、K8s enroll、Slurm enroll、SSH、逐节点 `POST /api/v1/nodes`）都必须带 cluster：创建时不存在 cluster 的，先按类型自动建一个默认 cluster 并归属当前用户，再写节点。

**2. Tenant 先以 `cluster.owner_user_id` 预留。**

- Cluster 带 `owner_user_id`；现阶段它就是 `User.ID`，授权按 owner 过滤，管理员全站可见。
- 后续引入 tenant / membership 时，把 tenant 挂到 cluster 上（加 `tenant_id` 或让 owner 指向 tenant 主体），**不改节点模型、不改注册令牌的归属链**。节点和令牌永远通过 cluster 间接获得租户归属。
- 不在此阶段建 tenant 表、不扩展 `User.Role`、不猜成员关系。

**3. 共享注册令牌归属 cluster，令牌本身即 scope。**

- 从 settings 里的全局单例迁到独立表 `node_enrollment_tokens`：`id`、`cluster_id`、`token_hash`、`token_prefix`、`created_at`、`revoked_at`。一个 cluster 同时只有一条活跃令牌；轮换保留旧行（`revoked_at` 置位）供审计，不物理删除。
- 管理接口带 cluster：`POST /api/v1/clusters/{uuid}/node-enrollment`（生成/轮换）、`GET`（状态）、`DELETE`（吊销）。`GET` 只回 `enabled`、`token_prefix`、`created_at`；完整 token 与 `install_command` 只在 POST 回一次。
- `POST /api/v1/nodes/enroll` 收到令牌后**先从 hash 反查 cluster_id**，节点自动归属该 cluster。请求体不再带任何 cluster 标识——命令里带 cluster_id 会让用户配错，且 agent 自报的归属不可信。
- 令牌泄露的影响面限制在所属 cluster：它只能给该 cluster 加节点，不能给别的 cluster 加节点，也不能读任何数据。

**4. 幂等键是 `(cluster_id, node_uuid)`。**

- agent 首次启动在 state 目录生成 16 字节随机 UUID，与 node token 一起存进 `node-enroll.json`（`0600`）。重装二进制、重启进程都沿用这个 UUID；删掉 state 目录等于一台新主机。
- server 按 `(cluster_id, node_uuid)` 查节点：不存在才走 `insertNodeTx` 守卫创建 connecting 节点并铸造 node token。所有节点插入仍只有 `insertNodeTx` 一个入口。
- 同一 UUID 在不同 cluster 是**两个**节点、两份凭据。节点跨 cluster 迁移是显式运维动作（删旧节点、在新 cluster 重新注册），注册本身不改写已有节点的 cluster 归属。
- `name` 缺省取主机名；`server_url` 是 agent 后续拨号的地址，必须是合法 http(s) 绝对地址，且**是 agent 自报事实**，不作为 server 侧可信来源。

**5. 已存在的 `(cluster_id, node_uuid)` 不重新发放凭据——除非固件证明物理同机。**

- 命中已有复合键时**不回 node token**，回 409 `NODE_ENROLL_REFUSED`（`params.reason: already_enrolled`）。agent 收到后继续用 `node-enroll.json` 里保存的身份，不重新注册，也不安装 re-enroll hook。
- 理由：共享令牌若能换回任意已存在节点的 node token，它就是"可铸造任意节点长期凭据"的总钥匙，与"共享令牌不是长期凭证"自相矛盾。UUID 可能从 DTO、日志或安装命令泄露，不能当持有证明。

**例外：物理同一台机器的自助找回。** 请求携带的 `host_system_uuid`（SMBIOS 固件 UUID，经 `proto.NormalizeHostSystemUUID` 规整）与该节点行已记录的固件值一致时，视为该机器找回自己的节点，回发该行的凭据。固件 UUID 是 128 位随机值，不属于任何 API DTO、UI 或日志的可见集合（节点清单只输出 `host_reported` 布尔），拿到共享令牌的人无法枚举——它证明的是"这台机器"，不是"知道这个 UUID"。

- 适用边界（有意收窄，两条之外的恢复仍走管理员）：
  - **覆盖**：同机重装后凭据失效或被轮换（身份文件仍在、UUID 命中、固件一致）；
  - **不覆盖**：丢失 state 目录——agent 生成全新 UUID，UUID 不命中，本例外无从发生；该机得到一个新节点行，旧行由管理员删除。
- **硬约束一（固件 UUID 升格为凭据级机密）**：固件值不进任何日志（服务端 enroll 日志只记 reason 与 UUID；agent 日志与观测管道同理）、不进任何 DTO。它一旦可被枚举，本例外就退化为"念 UUID 换凭据"。
- **硬约束二（撤销语义的回归声明）**：本例外使 `POST /nodes/{uuid}/token/regenerate` 对"以共享令牌安装的在线机器"**不再构成排除手段**——被踢机器的 agent 重启后会自动领回凭据（其配置文件保留 `ENROLL_TOKEN`）。排除这类机器的唯一手段是轮换或吊销共享注册令牌；对逐节点 token 安装的机器，regenerate 语义不变。
- 边界情形：主板更换后固件值改变，证明失效，回退管理员介入——换主板远比克隆装机罕见，方向安全（宁可多一次管理员参与，不开机器冒充的洞）；老版本 agent 与非 root（读不到 SMBIOS）不携带固件值，行为与没有本例外完全一致。
- 节点凭据的其他恢复路径仍是管理员：删除该节点后由 agent 用保留的 UUID 重新注册，或由管理员重新生成 token（`POST /api/v1/nodes/{uuid}/token/regenerate`，会踢掉当前连接）。re-enroll hook 仅在"server 从未见过这个复合键"时生效。

**6. 安装命令用环境变量传共享令牌，不放进参数列表。**

- 命令是 `curl -fsSL <server>/install.sh | AISEED_NODE_ENROLL_TOKEN=<token> sh -s -- --server <server>`，令牌不作为 `sh` 的参数出现。变量必须赋给管道右侧的 `sh`，赋给 `curl` 则脚本读不到。
- 理由：参数列表会被同机其他用户从 `ps` 读到。`--enroll-token` 仍被脚本接受，作为离线包与自动化场景的显式形式。
- 脚本把它写成 `configure --enroll`，共享令牌经 stdin 进配置；启动前从环境里清掉，restart 脚本里同样清掉。
- 环境变量形式与 `--enroll-token` 等价：两者都让脚本进入注册分支，令牌记为 `ENROLL_TOKEN` 而不是 `TOKEN`。

**7. 共享令牌只用来换取身份，不成为长期凭证。**

- 换到的 node token 写进 `<state>/aiseed-agent.conf`，连接、扇出、升级、终端都继续只认 node token；共享 token 从运行配置里清空，也不留在进程环境、systemd unit 或 restart 脚本中。
- `agentconf` 禁止 `--enroll-token` 与 `--token`、Slurm 接入令牌同时出现；只允许 `agent_dial`。
- 新主机没有已保存身份时，注册失败就是失败，不降级为匿名节点。server 暂时不可达时沿用 state 目录里已保存的身份，不因一次注册失败停工。

**8. 轮换与吊销按 cluster 生效。**

- 轮换只作废旧令牌，新令牌只对生成它的 cluster 有效；其它 cluster 的活跃令牌与所有已持有的 node token 不受影响。
- 对**该 cluster 内**未持有效 node token 的 agent（包括 node token 丢失后重新注册的），旧令牌一律失效；不给"重新注册"留后门，否则轮换可被绕过。
- 运维后果：轮换前应确认该 cluster 没有节点处于"凭据已失效、等待重新注册"的状态；这类节点需要用新命令重新安装。

**9. 节点名允许重复，标识一律用 UUID。**

- `name` 缺省取主机名，批量装机、克隆与容器场景很容易出现同名主机；server 不做重名冲突处理，也不给 `Node.Name` 加唯一索引。
- 节点身份由 `(cluster_id, node_uuid)` 决定（决策 4），名字只是显示名。UI 与 API 的节点选择一律以 UUID 为准；同一个 cluster 内同名节点靠 UUID、主机名或标签区分，可在接入后改名。

**10. 授权按 cluster scope，注册面保持单一用途。**

- `POST /api/v1/nodes/enroll` 是无 JWT 的恢复面路由，与 `POST /kube/enroll`、`POST /slurm/enroll` 同级；共享令牌本身是准入凭证，且只授权"创建节点"这一个动作。
- cluster 级管理接口（`GET/POST/DELETE /api/v1/clusters/{uuid}/node-enrollment`）按 `owner_user_id` 过滤：owner 与管理员可操作，其他用户 403。产品错误码为 `NODE_ENROLL_REFUSED`。
- 节点列表与详情在终态下按 cluster 的 owner 过滤；`scope_projects` 一类未填充的插件字段不参与本决策。
- 路由清单、平台限制路由快照同步更新；新增路由必须显式走快照校验，不靠"看起来只读"放行。
- 注册失败（未知令牌、已注册、守卫拒绝、字段非法）记日志并带来源地址与 cluster，便于发现令牌泄露；成功注册同样记日志。来源地址按可信代理规则取，不直接信任 `X-Forwarded-For` 的首个值。

**11. UI 只给一条可复用命令。**

- 「添加节点 → 不支持 SSH → Agent 发起连接」生成共享注册命令，不提供"单节点 / 批量"二选一：跑一次加一台、跑 N 次加 N 台，单节点是 N=1 的退化情形。它不创建 pending 节点、不监视上线。
- cluster 由用户当前所在的 cluster 上下文决定，不在命令表单里让用户填 cluster 标识（见决策 3）。生成命令即创建或轮换该 cluster 的共享令牌；完整值只随这次命令返回。
- 真的需要逐节点 token 的场景（`server_dial`、SSH、离线包）由连接方向决定，走各自原有流程。

**12. 身份文件记录机器标记；克隆的 state 目录在 agent 侧被识别并弃用。**

- `node-enroll.json` 除 `node_uuid` / `node_token` 外记录 `host_system_uuid`（保存身份时读取本机固件值；`omitempty`，旧文件读出零值，无需迁移）。
- agent 启动换凭据前比对：保存的机器标记与当前机器固件值**都非空且不一致** → 该 state 目录来自另一台机器（克隆镜像、快照恢复），弃用保存的身份，本机作为**新节点**注册，并打 Warn 日志。任一为空（旧文件、非 root 读不到 SMBIOS）→ 不校验，行为不变。
- 理由（对 2026-12-07 版"硬件指纹列为非目标"的改判）：风险的**种类**确实与复制 node token 相同，但共享令牌让每台机器都有身份文件，而克隆镜像是 GPU 节点的常规装机方式——**频率**不可比；且失败形态更恶劣：bad_token 是安静的拒绝（可见、可诊断），身份互踢是断流加名字跳变的正确性破坏（2026-12-08 生产事故实证）。检测必须发生在 agent 侧，因为只有 agent 能读到本机固件值；服务端的 `duplicate_agents` 只能事后发现，不能阻止。
- 服务端防线（决策 5 例外之外的静默拒发）：老版本 agent 手工拷贝身份文件到新机器时没有客户端检测——enroll 请求携带的固件值与行记录不一致时维持 409，新机器领不到别人的凭据。

### 二、第一阶段（当前已实现）与终态的差异

当前代码按下列单集群形态落地，它是终态 `type=normal` 且只有一个隐式 cluster 时的退化：

| 维度 | 第一阶段（当前代码） | 终态 |
|---|---|---|
| 令牌存储 | settings 单行 `node_enrollment`，全局单例 | `node_enrollment_tokens` 表，按 cluster 一条活跃令牌 |
| 令牌作用域 | 全局，能给任意节点加机器 | 绑定 cluster，只能给该 cluster 加节点 |
| 管理接口 | `/api/v1/node-enrollment`（无 cluster） | `/api/v1/clusters/{uuid}/node-enrollment` |
| 幂等键 | 全局 `node_uuid` | `(cluster_id, node_uuid)` |
| 节点归属 | 无 `cluster_id` | `ClusterID` 为唯一归属判定 |
| 授权 | GET 读权限、POST/DELETE 管理员（全站） | 按 cluster owner 过滤 |
| K8s/Slurm | `KubeClusterID` / `SlurmClusterID` 两张独立表 | 通用 Cluster 实体的配置子表 |

迁移顺序：建 `clusters` 表并为现有节点/K8s/Slurm 条目建默认 cluster（`owner_user_id` 取当前管理员）→ `nodes.cluster_id` 双写并回填 → 令牌表按 cluster 建行、全局令牌落入默认 cluster → 管理接口迁到 cluster 路径 → 读点全部切到 `cluster_id` 后删冗余列。**迁移完成前，不允许创建第二个 cluster**：否则旧令牌与全局幂等键会把两个 cluster 的节点混在一起。

## 取舍

1. **共享注册令牌 vs 逐节点命令（选共享）。** 逐节点命令的 token 就是身份，生成时已绑定一台空节点；共享令牌把"创建节点"推迟到 agent 真正出现，命令可贴到任意多台机器。代价是 state 目录多一份身份文件，且要处理 UUID 冲突与幂等。
2. **一个可轮换令牌 vs 一次性邀请码表（选一个可轮换）。** 邀请码表更细粒度，但要一整套签发、列表、过期与审计界面；按 cluster 一个可轮换令牌已能实现分批放行（按 cluster 轮换）。
3. **UUID 幂等 vs 按名字/主机名合并（选 UUID）。** 主机名会重、会改，按名字会把两台机器合成一个节点；UUID 存在 state 目录里，重装仍认得同一台主机。终态下幂等键加 `cluster_id` 而非改成名字。复制 state 目录会复制身份的风险由 agent 侧克隆检测阻止（决策 12）；服务端按名字反查（GPUStack 的 `existence-check` 形态）明确不做——名字是可枚举的自证。
4. **凭据找回的三种形态（选机器证明找回）。** 按 UUID/name 找回（GPUStack）：可枚举的自证，共享令牌成为总钥匙，否。完全不回（原决策）：边界最清晰，但同机重装的自愈也没有，运维代价由生产 bad_token 机器长期承担。机器证明找回（2026-12-08 新增）：固件 UUID 已随每次 hello 落库、且从未外泄（`host_reported` 是其唯一 API 形态，布尔），这使它成为决策 5 威胁模型内的最小开口——只证明"物理上同一台机器"。代价两条写入硬约束：固件值升格为凭据级机密；`token/regenerate` 对共享令牌安装的机器不再是排除手段（排除改走共享令牌轮换/吊销）。
5. **令牌走环境变量 vs 走参数（选环境变量）。** 参数更直观，但会进 `ps` 与 shell history；环境变量对自动化与审计更安全，`--enroll-token` 作为显式形式保留。
6. **UI 保留「单节点专属 token」选项 vs 只给可复用命令（选后者）。** 共享命令覆盖单节点情形，二选一只会多出一套必须维护的 pending 节点流程。
7. **通用 Cluster 实体 vs 并行加通用 `cluster_id`（选通用实体）。** 并行加列改动小、向后兼容，但 K8s/Slurm 的专用外键与通用列长期并存，归属语义会漂移——两个 DaemonSet 条目选中同一节点这类冲突（ADR 0052 修订 2 的 `node_taken`）会同时有两套判定。通用实体让"一个节点只属于一个 cluster"只有一处判定。代价是迁移现有 K8s/Slurm 数据是硬活，且本阶段必须禁止创建第二个 cluster。
8. **Tenant 用 owner 预留 vs 一并建模（选预留）。** 当前连 tenant 实体都不存在，一步建 tenant/membership/cluster 三层会把未验证的租户模型固化进数据层。用 `owner_user_id` 预留，后续 tenant 挂到 cluster 上即可，节点与令牌的归属链不变。代价是现阶段的多租户隔离只到"按用户 owner"，不是完整租户语义。
9. **身份归 agent vs 归 server（选 agent）。** GPUStack 由 server 生成 worker UUID 并忽略客户端上报，身份是 server 资产；我们在零侵入约束下让 agent 从 state 目录自带身份，才能做到重装二进制沿用同一节点。代价是 server 必须把 UUID 当不可信输入处理——这也正是"命中已有复合键不回凭据"的原因。
10. **注册令牌专用 vs 复用 bootstrap 令牌（选专用）。** GPUStack 的 worker token 走标准认证层，能访问其它 system route；我们只允许它调一个注册接口。代价是没有集群级 API 复用，但泄露面小得多；终态的 cluster scope 只加在管理接口上，不把注册令牌升格为通用凭证。

## 后果

- 终态新增持久化事实：`clusters` 表（含 `owner_user_id`）、`nodes.cluster_id`、`node_enrollment_tokens` 表；`kube_clusters` / `slurm_clusters` 增加 `cluster_id` 并退化为配置子表。
- 第一阶段已落地：`internal/server/store/node_enrollment_token.go`（settings 中的 hash/prefix、轮换、吊销、`EnrollNode`）与 `internal/agent/nodeenroll`（UUID、身份文件、自注册与拒绝解析）；`internal/server/api/node_enrollment.go` 与 DTO；`internal/server/provision.EnrollmentInstallCommand`；`install.sh` 支持 `--enroll-token` / `AISEED_NODE_ENROLL_TOKEN`。这些在迁移期保留，语义收窄到默认 cluster。
- `POST /api/v1/nodes/enroll` 是无 JWT 恢复面路由；管理接口第一阶段挂在读权限/管理员之后，终态改挂 cluster owner。通用 settings 接口拒绝直接写 `node_enrollment`。
- `cmd/aiseed-agent` 在连接前用共享令牌换 node token；`--enroll-token` 被保留在升级后的启动参数里，但启动环境里的变量被清掉。
- 不新增独立入口，也不在「单节点 / 批量」之间让用户做选择。「添加节点 → 不支持 SSH → Agent 发起连接」统一生成这条可复用命令，共用安装目录/systemd 选项与命令展示逻辑；它不创建 pending 节点、不监视上线。
- `server_dial` + 不支持 SSH 仍走逐节点 `POST /api/v1/nodes`：其 agent 不会主动连接 server，无法自注册，离线命令保留节点专属 token；`agentconf.Validate` 与 `install.sh` 都显式拒绝共享令牌与 `server_dial` 组合。
- 节点凭据恢复：固件证明同机时 agent 自助（决策 5 例外）；丢失 state 目录不在覆盖内——agent 生成新 UUID 得到新节点行，旧行由管理员删除；其余情形管理员参与（删除节点后重新注册，或重新生成 token）。
- **撤销语义回归**：对以共享令牌安装的机器，`token/regenerate` 只断当前连接，不构成排除（agent 重启即凭固件领回）；排除这类机器要轮换或吊销共享注册令牌。
- **固件 UUID 是凭据级机密**：不进日志与观测管道、不进任何 DTO；enroll 失败日志只记 reason 与 node UUID。新增任何输出节点机器标识的接口前，先过这条约束。
- `node-enroll.json` 记录机器标记（决策 12）；克隆的 state 目录在新机器上被检测弃用，作为新节点注册。
- 安装脚本的启动后校验：systemd 路径 `systemctl is-active`、nohup 路径等待（默认 5 秒，`AISEED_WAIT_AGENT_SECONDS` 可调/置 0 跳过）后探活，失败打印 `agent.log` 尾部并以非零退出。"安装成功"自此包含"agent 进程已存活"；凭据被服务端拒绝类失败不在脚本可见范围，由服务端拒绝列表与节点列表承担。
- 文档：`docs/how-to/connect-nodes.md`、`docs/reference/cli.md`、`docs/reference/api.md`、`docs/how-to/troubleshooting.md` 与 `CONTEXT.md` 与第一阶段一致；终态落地时必须同步 cluster 上下文与按 owner 过滤的说明。
- **迁移完成前不得创建第二个 cluster**：全局单例令牌与全局 UUID 幂等键无法区分两个 cluster 的节点，强行开放会把不同租户的节点混为同一身份。

## 评审与修订记录

- 2026-12-07 初次接受时，评审发现四处实现不一致并在接受前修正：已存在 UUID 的凭据发放（改为 409 不回凭据）、节点名唯一性（允许重复）、令牌传递形式（改环境变量）、轮换语义（改为影响所有未持有效凭据的 agent）。
- 2026-12-07 入口合并：删除「单节点 / 批量注册」的二选一，共享命令是唯一形态；`buildInstallCommand` 因与 `appendInstallOptions` 重复而删除；`shellQuoteArg` 抽到共享模块。
- 2026-12-07 终态修订：按"节点终态支持多租户与 cluster"重述决策 1–4、8、10，新增通用 Cluster 实体、`owner_user_id` 预留、按 cluster 的令牌与 scope、复合幂等键及迁移顺序；补齐与 GPUStack 的完整对照。当前代码保持第一阶段形态，本次修订不改代码。
- 2026-12-08 生产事故修订：三台机器共用一条命令致同一节点身份互踢（现场节点 ca6a578，名字每 10–19 秒换一次）。根因三项已修：`own_unit` 按 token 误判致旧 unit 占锁、克隆身份文件复用（决策 12 落地）、安装成功不等于 agent 存活（启动后校验落地）。同日改判"硬件指纹"非目标（原判低估了克隆装机的频率与失败形态），新增决策 5 例外（固件同机自助找回，附两条硬约束）与决策 12；**按固件反查节点明确列为非目标**——虚拟机黄金镜像可共享 SMBIOS UUID，按固件反查会把克隆 VM"找回"到同一节点行上，以凭据级互踢重现本次事故。
