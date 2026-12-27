# ADR 0088: 共享注册令牌让普通节点复用一条安装命令

日期：2026-12-07 · 状态：已接受（2026-12-08 修订：克隆身份检测、固件 UUID 例外条款、安装启动后校验；2026-12-09 修订：撤回未实施的通用 Cluster 与租户终态，演进边界由 [ADR 0089](0089-model-and-api-management-boundaries.md) 取代）
关联：沿用 [ADR 0051](0051-agent-launch-configuration-file.md) 的 `<state>/aiseed-agent.conf` 作为连接配置唯一落点；[ADR 0052](0052-kubernetes-nodes.md) 的 Kubernetes 集群接入与 [ADR 0075](0075-slurm-allocates-node-cards.md) 的 Slurm 集群接入维持各自实体和协议；节点身份的判定仍遵守 [ADR 0074](0074-node-connection-state-from-sessions.md)；错误响应推广 [ADR 0067](0067-runtime-outcomes-as-codes.md) 的 ProductError；server 不自报对外地址，命令里的 `--server` 由持有地址的一方给出（[ADR 0025](0025-server-holds-no-external-address.md)）。

## 背景

普通节点走 `POST /api/v1/nodes`：server 先建 connecting 节点并铸造该节点专属 token，再把 token 嵌进 `install_command`。于是每加一台机器都要回控制台复制一条**不同**的命令；批量上架时这条命令成了最易贴错的一环。

Kubernetes 集群已经用一套集群级接入令牌让 DaemonSet 里的每个 agent 自注册（`POST /kube/enroll`），Slurm 也有 `/slurm/enroll`；GPUStack 的 worker 是同一思路：服务端持有一个共享注册凭证，worker 首次启动用它换自己的凭据。三者共同点是**注册凭证与连接身份分开**。本决策把这一形态带给普通 `agent_dial` 节点。

共享注册解决的是普通节点批量安装，不据此预设通用 Cluster 或租户模型。当前采用站点级共享令牌与全局节点 UUID；它不提供租户隔离，泄露可能让未授权机器注册到本站点，需要管理员轮换或吊销。是否增加组织与资源隔离，按 [ADR 0089](0089-model-and-api-management-boundaries.md) 的实际需求单独决策，不能把尚未建立的租户边界写成已有安全保证。

这里的“没有租户隔离”只描述当前节点接入凭据的站点级范围，不是对业务资源隔离的长期设计。ADR 0103 已成为租户身份和资源治理的权威来源：节点与 GPU 仍是平台共享事实，租户使用必须通过 node/GPU grant、调度过滤和运行时设备授予；共享注册令牌不能代表任何租户，也不能访问租户业务 API。

## 范围与非目标

包含：

- 普通 `agent_dial` 节点的批量注册：管理员生成一次共享注册令牌、得到一条通用安装命令，agent 首次启动自行换取 node token。
- 站点级注册令牌的生成、轮换、吊销，以及它与每节点连接身份的边界。

不包含：

- 通用 Cluster、Project、租户实体、成员体系与所有权预留字段；不改变 `User` 的 `admin|user` 角色。
- Kubernetes DaemonSet 注册路径，继续用 `POST /api/v1/kube/enroll`；Slurm 计算节点继续用 `POST /api/v1/slurm/enroll`。各自实体、注册协议与幂等键不变。
- SSH 向导、离线包与逐节点 `POST /api/v1/nodes` 路径。
- `server_dial` 节点：它没有 server 地址，不能自注册；server 主动连接 agent 的监听、握手、session 判定与升级推送链路均不改变，令牌语义仍是逐节点专属。
- **按固件 UUID 反查节点**（UUID 未命中时以固件找回身份）：见决策 5 例外的适用边界，明确不做。
- Prometheus 与告警能力。

## 与 GPUStack 的对应

| GPUStack | 本决策 | 说明 |
|---|---|---|
| worker `--token`（cluster-scoped SYSTEM 凭证） | 站点级共享注册令牌 | 只授权普通节点注册，不提供 cluster 或租户隔离 |
| worker UUID / 本地身份 | `node-enroll.json` 里的 `node_uuid` | 身份由 worker/agent 侧生成；按全局节点 UUID 判重 |
| 服务端分配 `worker_uuid`、忽略客户端上报 | 客户端生成 UUID、服务端信任 | **本质差异**：GPUStack 把身份当 server 资产，我们把身份当 agent 资产（零侵入约束下的选择） |
| 按 `external_id`/`worker_uuid`/name 重注册并复用记录、回传新凭据 | 命中已有节点 UUID 后仅当 `host_system_uuid` 证明物理同机才回凭据，否则 409 不回凭据 | **本质差异**：GPUStack 的 name+existence-check 标签是 worker 的自我声明；我们的机器证明（固件 UUID）不在任何 UI/API 可见集合内，共享令牌换不走别人的节点 |
| worker 名强制唯一、冲突自动加 `-1` | 节点名允许重复，标识一律用 UUID | 批量装机同名主机是常态，按显示名拒绝注册会违背本决策目标 |
| 注册响应下发 `worker_config` | 无配置下发，agent 用本地 `aiseed-agent.conf` | 配置一直走本地 agentconf（ADR 0051） |
| 参数 `--token` 传给安装脚本 | 环境变量 `AISEED_NODE_ENROLL_TOKEN` 传给管道右侧 `sh` | 参数会进 `ps`；环境变量形式更安全 |
| 注册凭证走标准认证层（SYSTEM principal + cluster scope） | 专用受限凭证，只能调 `POST /api/v1/nodes/enroll` | 我们不用 bootstrap 令牌开放通用 API；注册面保持单一用途 |
| token 长期稳定，文档中无轮换流程 | 管理员可轮换/吊销本站点的共享令牌 | 轮换影响所有仍需用旧共享令牌换取 node token 的 agent |

这是借鉴机制，不是照搬 GPUStack 的 API 或数据模型；上面标为"本质差异"的三行是按本项目零侵入约束与凭据边界要求主动选择的，不是尚未追平的能力差距。

## 决策

**1. 共享注册只服务普通节点的 `agent_dial` 接入。**

沿用现有节点、Kubernetes 与 Slurm 实体，不新增通用 Cluster，不回填节点所有者，不将批量安装扩展成资源隔离改造。

**2. 共享令牌是站点级单例。**

在 settings 的 `node_enrollment` 行保存带类型的 hash、prefix 与创建时间，通用 settings 接口不得直接改写。保留专用管理入口，不新增注册令牌表或预留租户字段。

**3. 管理接口与注册接口分开。**

- `POST /api/v1/node-enrollment` 生成或轮换，`GET` 查询状态，`DELETE` 吊销；完整 token 与 `install_command` 只在 POST 返回一次。
- `POST /api/v1/nodes/enroll` 校验共享令牌后按请求中的节点 UUID 注册；不接受调用方声明一个尚不存在的 cluster 或租户归属。
- 注册令牌不能调用管理 API，也不能充当推理 API 令牌。

**4. 按全局 `node_uuid` 判重。**

- agent 首次启动在 state 目录生成 16 字节随机 UUID，与 node token 一起存进 `node-enroll.json`（`0600`）。重装二进制、重启进程都沿用这个 UUID；删掉 state 目录等于一台新主机。
- server 按节点 UUID 查节点：不存在才走 `insertNodeTx` 守卫创建 connecting 节点并铸造 node token。所有节点插入仍只有 `insertNodeTx` 一个入口。
- 已有 UUID 的处理遵守决策 5；注册不改写已有节点的归属或为同一 UUID 创建第二份身份。
- `name` 缺省取主机名；`server_url` 是 agent 后续拨号的地址，必须是合法 http(s) 绝对地址，且**是 agent 自报事实**，不作为 server 侧可信来源。

**5. 已存在的节点 UUID 不重新发放凭据——除非固件证明物理同机。**

- 命中已有节点 UUID 时**不回 node token**，回 409 `NODE_ENROLL_REFUSED`（`params.reason: already_enrolled`）。agent 收到后继续用 `node-enroll.json` 里保存的身份，不重新注册，也不安装 re-enroll hook。
- 理由：共享令牌若能换回任意已存在节点的 node token，它就是"可铸造任意节点长期凭据"的总钥匙，与"共享令牌不是长期凭证"自相矛盾。UUID 可能从 DTO、日志或安装命令泄露，不能当持有证明。

**例外：物理同一台机器的自助找回。** 请求携带的 `host_system_uuid`（SMBIOS 固件 UUID，经 `proto.NormalizeHostSystemUUID` 规整）与该节点行已记录的固件值一致时，视为该机器找回自己的节点，回发该行的凭据。固件 UUID 是 128 位随机值，不属于任何 API DTO、UI 或日志的可见集合（节点清单只输出 `host_reported` 布尔），拿到共享令牌的人无法枚举——它证明的是"这台机器"，不是"知道这个 UUID"。

- 适用边界（有意收窄，两条之外的恢复仍走管理员）：
  - **覆盖**：同机重装后凭据失效或被轮换（身份文件仍在、UUID 命中、固件一致）；
  - **不覆盖**：丢失 state 目录——agent 生成全新 UUID，UUID 不命中，本例外无从发生；该机得到一个新节点行，旧行由管理员删除。
- **硬约束一（固件 UUID 升格为凭据级机密）**：固件值不进任何日志（服务端 enroll 日志只记 reason 与 UUID；agent 日志与观测管道同理）、不进任何 DTO。它一旦可被枚举，本例外就退化为"念 UUID 换凭据"。
- **硬约束二（撤销语义的回归声明）**：本例外使 `POST /nodes/{uuid}/token/regenerate` 对"以共享令牌安装的在线机器"**不再构成排除手段**——被踢机器的 agent 重启后会自动领回凭据（其配置文件保留 `ENROLL_TOKEN`）。排除这类机器的唯一手段是轮换或吊销共享注册令牌；对逐节点 token 安装的机器，regenerate 语义不变。
- 边界情形：主板更换后固件值改变，证明失效，回退管理员介入——换主板远比克隆装机罕见，方向安全（宁可多一次管理员参与，不开机器冒充的洞）；老版本 agent 与非 root（读不到 SMBIOS）不携带固件值，行为与没有本例外完全一致。
- 节点凭据的其他恢复路径仍是管理员：删除该节点后由 agent 用保留的 UUID 重新注册，或由管理员重新生成 token（`POST /api/v1/nodes/{uuid}/token/regenerate`，会踢掉当前连接）。re-enroll hook 仅在"server 从未见过这个节点 UUID"时生效。

**6. 安装命令用环境变量传共享令牌，不放进参数列表。**

- 命令是 `curl -fsSL <server>/install.sh | AISEED_NODE_ENROLL_TOKEN=<token> sh -s -- --server <server>`，令牌不作为 `sh` 的参数出现。变量必须赋给管道右侧的 `sh`，赋给 `curl` 则脚本读不到。
- 理由：参数列表会被同机其他用户从 `ps` 读到。`--enroll-token` 仍被脚本接受，作为离线包与自动化场景的显式形式。
- 脚本把它写成 `configure --enroll`，共享令牌经 stdin 进配置；启动前从环境里清掉，restart 脚本里同样清掉。
- 环境变量形式与 `--enroll-token` 等价：两者都让脚本进入注册分支，令牌记为 `ENROLL_TOKEN` 而不是 `TOKEN`。

**7. 共享令牌只用来换取身份，不成为长期凭证。**

- 换到的 node token 写进 `<state>/aiseed-agent.conf`，连接、扇出、升级、终端都继续只认 node token；共享 token 从运行配置里清空，也不留在进程环境、systemd unit 或 restart 脚本中。
- `agentconf` 禁止 `--enroll-token` 与 `--token`、Slurm 接入令牌同时出现；只允许 `agent_dial`。
- 新主机没有已保存身份时，注册失败就是失败，不降级为匿名节点。server 暂时不可达时沿用 state 目录里已保存的身份，不因一次注册失败停工。

**8. 轮换与吊销作用于本站点的共享注册令牌。**

- 轮换作废旧共享令牌，已持有的有效 node token 不受影响；Kubernetes、Slurm 与逐节点凭证不随它轮换。
- 所有仍需换取 node token 的 agent（包括 node token 丢失后重新注册的）均不能再用旧共享令牌；不给"重新注册"留后门，否则轮换可被绕过。
- 运维后果：轮换前应确认是否有节点处于"凭据已失效、等待重新注册"的状态；这类节点需要用新命令重新安装。影响范围是本站点，不承诺按节点池或租户单独轮换。

**9. 节点名允许重复，标识一律用 UUID。**

- `name` 缺省取主机名，批量装机、克隆与容器场景很容易出现同名主机；server 不做重名冲突处理，也不给 `Node.Name` 加唯一索引。
- 节点身份由 UUID 决定（决策 4），名字只是显示名。UI 与 API 的节点选择一律以 UUID 为准；同名节点靠 UUID、主机名或标签区分，可在接入后改名。

**10. 管理接口沿用读权限与管理员权限，注册面保持单一用途。**

- `POST /api/v1/nodes/enroll` 是无 JWT 的恢复面路由，与 `POST /kube/enroll`、`POST /slurm/enroll` 同级；共享令牌本身是准入凭证，且只授权"创建节点"这一个动作。
- `GET /api/v1/node-enrollment` 经管理身份与读权限检查；`POST/DELETE` 只允许管理员。注册拒绝沿用 `NODE_ENROLL_REFUSED`。
- 节点列表与详情的既有权限不变；`scope_projects` 一类未填充的插件字段不参与本决策。
- 路由清单、平台限制路由快照同步更新；新增路由必须显式走快照校验，不靠"看起来只读"放行。
- 注册失败（未知令牌、已注册、守卫拒绝、字段非法）记日志并带来源地址与节点 UUID，便于发现令牌泄露；成功注册同样记日志。来源地址按可信代理规则取，不直接信任 `X-Forwarded-For` 的首个值；固件值仍不得进入日志。

**11. UI 只给一条可复用命令。**

- 「添加节点 → 不支持 SSH → Agent 发起连接」生成共享注册命令，不提供"单节点 / 批量"二选一：跑一次加一台、跑 N 次加 N 台，单节点是 N=1 的退化情形。它不创建 pending 节点、不监视上线。
- 管理员生成命令即创建或轮换本站点的共享令牌；完整值只随这次命令返回，不增加 cluster 或租户选择步骤。
- 真的需要逐节点 token 的场景（`server_dial`、SSH、离线包）由连接方向决定，走各自原有流程。

**12. 身份文件记录机器标记；克隆的 state 目录在 agent 侧被识别并弃用。**

- `node-enroll.json` 除 `node_uuid` / `node_token` 外记录 `host_system_uuid`（保存身份时读取本机固件值；`omitempty`，旧文件读出零值，无需迁移）。
- agent 启动换凭据前比对：保存的机器标记与当前机器固件值**都非空且不一致** → 该 state 目录来自另一台机器（克隆镜像、快照恢复），弃用保存的身份，本机作为**新节点**注册，并打 Warn 日志。任一为空（旧文件、非 root 读不到 SMBIOS）→ 不校验，行为不变。
- 理由（对 2026-12-07 版"硬件指纹列为非目标"的改判）：风险的**种类**确实与复制 node token 相同，但共享令牌让每台机器都有身份文件，而克隆镜像是 GPU 节点的常规装机方式——**频率**不可比；且失败形态更恶劣：bad_token 是安静的拒绝（可见、可诊断），身份互踢是断流加名字跳变的正确性破坏（2026-12-08 生产事故实证）。检测必须发生在 agent 侧，因为只有 agent 能读到本机固件值；服务端的 `duplicate_agents` 只能事后发现，不能阻止。
- 服务端防线（决策 5 例外之外的静默拒发）：老版本 agent 手工拷贝身份文件到新机器时没有客户端检测——enroll 请求携带的固件值与行记录不一致时维持 409，新机器领不到别人的凭据。

## 取舍

1. **共享注册令牌 vs 逐节点命令（选共享）。** 逐节点命令的 token 就是身份，生成时已绑定一台空节点；共享令牌把"创建节点"推迟到 agent 真正出现，命令可贴到任意多台机器。代价是 state 目录多一份身份文件，且要处理 UUID 冲突与幂等。
2. **一个可轮换令牌 vs 一次性邀请码表（选一个可轮换）。** 邀请码表更细粒度，但要一整套签发、列表、过期与审计界面；站点级共享令牌足以满足当前批量安装需求，代价是不能按节点池分别授权或吊销。
3. **UUID 幂等 vs 按名字/主机名合并（选 UUID）。** 主机名会重、会改，按名字会把两台机器合成一个节点；UUID 存在 state 目录里，重装仍认得同一台主机。复制 state 目录会复制身份的风险由 agent 侧克隆检测阻止（决策 12）；服务端按名字反查（GPUStack 的 `existence-check` 形态）明确不做——名字是可枚举的自证。
4. **凭据找回的三种形态（选机器证明找回）。** 按 UUID/name 找回（GPUStack）：可枚举的自证，共享令牌成为总钥匙，否。完全不回（原决策）：边界最清晰，但同机重装的自愈也没有，运维代价由生产 bad_token 机器长期承担。机器证明找回（2026-12-08 新增）：固件 UUID 已随每次 hello 落库、且从未外泄（`host_reported` 是其唯一 API 形态，布尔），这使它成为决策 5 威胁模型内的最小开口——只证明"物理上同一台机器"。代价两条写入硬约束：固件值升格为凭据级机密；`token/regenerate` 对共享令牌安装的机器不再是排除手段（排除改走共享令牌轮换/吊销）。
5. **令牌走环境变量 vs 走参数（选环境变量）。** 参数更直观，但会进 `ps` 与 shell history；环境变量对自动化与审计更安全，`--enroll-token` 作为显式形式保留。
6. **UI 保留「单节点专属 token」选项 vs 只给可复用命令（选后者）。** 共享命令覆盖单节点情形，二选一只会多出一套必须维护的 pending 节点流程。
7. **按当前需求保留节点模型。** 通用 Cluster、租户归属与成员体系不在本节点注册协议中；租户身份、资源 grant 和迁移边界由 [ADR 0103](0103-tenant-identity-and-resource-governance.md) 统一定义，本 ADR 不预留节点注册侧的租户字段。这不宣称当前系统已有租户隔离。
8. **身份归 agent vs 归 server（选 agent）。** GPUStack 由 server 生成 worker UUID 并忽略客户端上报，身份是 server 资产；我们在零侵入约束下让 agent 从 state 目录自带身份，才能做到重装二进制沿用同一节点。代价是 server 必须把 UUID 当不可信输入处理——这也正是"命中已有节点 UUID 不回凭据"的原因。
9. **注册令牌专用 vs 复用 bootstrap 令牌（选专用）。** GPUStack 的 worker token 走标准认证层，能访问其它 system route；我们只允许它调一个注册接口，不把注册令牌升格为通用凭证。

## 后果

- 已落地：`internal/server/store/node_enrollment_token.go`（settings 中的 hash/prefix、轮换、吊销、`EnrollNode`）与 `internal/agent/nodeenroll`（UUID、身份文件、自注册与拒绝解析）；`internal/server/api/node_enrollment.go` 与 DTO；`internal/server/provision.EnrollmentInstallCommand`；`install.sh` 支持 `--enroll-token` / `AISEED_NODE_ENROLL_TOKEN`。本次撤回终态设计不新增表、列或迁移。
- `POST /api/v1/nodes/enroll` 是无 JWT 恢复面路由；管理接口挂在读权限/管理员之后。通用 settings 接口拒绝直接写 `node_enrollment`。
- `cmd/aiseed-agent` 在连接前用共享令牌换 node token；`--enroll-token` 被保留在升级后的启动参数里，但启动环境里的变量被清掉。
- 不新增独立入口，也不在「单节点 / 批量」之间让用户做选择。「添加节点 → 不支持 SSH → Agent 发起连接」统一生成这条可复用命令，共用安装目录/systemd 选项与命令展示逻辑；它不创建 pending 节点、不监视上线。
- `server_dial` + 不支持 SSH 仍走逐节点 `POST /api/v1/nodes`：其 agent 不会主动连接 server，无法自注册，离线命令保留节点专属 token；`agentconf.Validate` 与 `install.sh` 都显式拒绝共享令牌与 `server_dial` 组合。
- 节点凭据恢复：固件证明同机时 agent 自助（决策 5 例外）；丢失 state 目录不在覆盖内——agent 生成新 UUID 得到新节点行，旧行由管理员删除；其余情形管理员参与（删除节点后重新注册，或重新生成 token）。
- **撤销语义回归**：对以共享令牌安装的机器，`token/regenerate` 只断当前连接，不构成排除（agent 重启即凭固件领回）；排除这类机器要轮换或吊销共享注册令牌。
- **固件 UUID 是凭据级机密**：不进日志与观测管道、不进任何 DTO；enroll 失败日志只记 reason 与 node UUID。新增任何输出节点机器标识的接口前，先过这条约束。
- `node-enroll.json` 记录机器标记（决策 12）；克隆的 state 目录在新机器上被检测弃用，作为新节点注册。
- 安装脚本的启动后校验：systemd 路径 `systemctl is-active`、nohup 路径等待（默认 5 秒，`AISEED_WAIT_AGENT_SECONDS` 可调/置 0 跳过）后探活，失败打印 `agent.log` 尾部并以非零退出。"安装成功"自此包含"agent 进程已存活"；凭据被服务端拒绝类失败不在脚本可见范围，由服务端拒绝列表与节点列表承担。
- 文档：`docs/how-to/connect-nodes.md`、`docs/reference/cli.md`、`docs/reference/api.md`、`docs/how-to/troubleshooting.md` 与 `CONTEXT.md` 继续描述当前站点级注册行为；不增加通用 cluster 上下文或按 owner 过滤的承诺。

## 评审与修订记录

- 2026-12-09：撤回未实施的通用 Cluster、租户预留及迁移终态，以 [ADR 0089](0089-model-and-api-management-boundaries.md) 为准。删除终态表结构、owner 回填、复合幂等键和迁移门禁；当前站点级注册、权限及决策 5、12 的节点安全边界不变，不修改运行时代码或放宽现有校验。
- 2026-12-07 初次接受时，评审发现四处实现不一致并在接受前修正：已存在 UUID 的凭据发放（改为 409 不回凭据）、节点名唯一性（允许重复）、令牌传递形式（改环境变量）、轮换语义（改为影响所有未持有效凭据的 agent）。
- 2026-12-07 入口合并：删除「单节点 / 批量注册」的二选一，共享命令是唯一形态；`buildInstallCommand` 因与 `appendInstallOptions` 重复而删除；`shellQuoteArg` 抽到共享模块。
- 2026-12-07 曾引入未实施的通用 Cluster 与租户终态；该方向于 2026-12-09 撤回，原文可从 Git 历史查阅，不再作为实施依据。
- 2026-12-08 生产事故修订：三台机器共用一条命令致同一节点身份互踢（现场节点 ca6a578，名字每 10–19 秒换一次）。根因三项已修：`own_unit` 按 token 误判致旧 unit 占锁、克隆身份文件复用（决策 12 落地）、安装成功不等于 agent 存活（启动后校验落地）。同日改判"硬件指纹"非目标（原判低估了克隆装机的频率与失败形态），新增决策 5 例外（固件同机自助找回，附两条硬约束）与决策 12；**按固件反查节点明确列为非目标**——虚拟机黄金镜像可共享 SMBIOS UUID，按固件反查会把克隆 VM"找回"到同一节点行上，以凭据级互踢重现本次事故。
