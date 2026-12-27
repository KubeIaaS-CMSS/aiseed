# 第 9 项：租户、账号与资源治理实施方案

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 在保留 AISeed 当前单机、单站点和本地管理员体验的前提下，建立可验证的租户隔离、账号身份、租户角色、资源归属、配额准入与审计边界。

**Architecture:** 请求进入 server 后先解析身份，再解析 `active tenant`，形成不可变的 `Principal`；所有业务读写只能通过带租户范围的 store/service 接口执行。租户拥有的业务资源使用明确的 `tenant_id` 列，平台节点/GPU 等共享事实使用显式、带类型的授权表；配额采用事务内 reservation，避免并发创建超配。单机 SQLite 仍是零值配置的默认后端，外部 MySQL/HA 只作为后续显式部署形态。

**Tech Stack:** Go、GORM/glebarez SQLite、现有 `internal/server/auth`、`internal/server/store`、`internal/server/api`、React/RTL、OIDC（第二阶段）、VictoriaMetrics/VictoriaLogs（观测与审计导出按现有接缝）。

---

## 1. 边界和不可违反的约束

第 9 项只在用户明确确认 ADR 0103 的实施范围后开始编码。本计划本身不改变生产代码、数据库 schema、登录行为或现有 API。

必须保持以下事实：

- 不恢复旧的控制面集群运行时、dqlite、复制 SQLite 或集群命令。
- `app.Config` 零值仍打开单机 SQLite；多租户不是 HA 实现。
- 现有本地管理员登录、`reset-password`、agent 注册 token、SSH 恢复凭据和平台 token 的用途不能混成一个凭证体系。
- server 是唯一的授权和配额判断方；UI、CLI、AI 助手、MCP 和 agent 都不能自行扩大权限。
- entity 与 DTO 分离；错误通过稳定 code 加参数表达；新增持久化事实使用具名类型和带类型列/表，不使用 `Meta`/`Extra` 口袋。
- 任何跨租户 ID、文件路径、日志流、统计、缓存、SSE、终端和导出都必须有负例测试。
- 迁移遇到无法可靠判断历史归属的数据时必须阻断并报告未知，不能猜测归属。

非目标：本项不实现计费、结算、资源市场、组织层级项目、自动成本分摊、SAML、通用集群编排或跨站点复制。

## 2. 需要在实施前确认的产品决策

以下选择会改变 schema 和 API，实施前必须写回 ADR 0103 的 `decision` 字段：

1. 账号是否允许加入多个租户。建议 schema 支持多个 `TenantMembership`，首期可以用产品策略限制为单租户。
2. 首期是否只交付本地账号，OIDC 放到第二阶段。建议先完成本地账号、成员和租户切换，再接 OIDC。
3. 是否保留全局管理员。建议保留一个受 `LocalAdmin` 保护的 break-glass 管理员，并把全局管理员访问记录进审计。
4. 节点、GPU、存储和模型是否允许平台共享。建议节点/GPU 默认平台共享，模型和存储默认租户独占，显式授权后才可只读共享。
5. 资源转移是否允许。建议允许平台管理员发起，源租户管理员和目标租户管理员二次确认；转移必须原子、可审计、可回滚。
6. 配额是硬拒绝还是允许审批超额。建议首期硬拒绝，审批和临时豁免另开 ADR。
7. 配额是否只按租户计算，还是再分项目/成员。建议首期只按租户，避免引入尚未定义的 Project 层级。
8. 平台 token 是否绑定单一租户。建议 token 必须绑定一个租户；全局管理员 token 不能隐式携带所有租户，跨租户操作必须走显式管理接口。
9. 是否需要项目/工作空间层级。建议第 9 项不引入，等真实需求出现后单独设计。
10. 审计保留时间与导出方式。建议主库保留可检索摘要，详细导出走现有日志/导出接缝，默认保留 180 天。

## 3. 领域模型

### 3.1 核心实体

拟新增 `internal/server/store/entities_tenant.go`，每个实体都有明确字段，不使用通用 JSON：

| 实体 | 关键字段 | 约束 |
| --- | --- | --- |
| `Tenant` | `ID`, `Slug`, `DisplayName`, `State`, `CreatedAt`, `UpdatedAt` | `Slug` 唯一；`active`、`suspended`、`deleting` 状态有限集合 |
| `Identity` | `ID`, `Provider`, `Subject`, `Email`, `UserID`, `CreatedAt`, `LastSeenAt` | `(Provider, Subject)` 唯一；本地身份使用固定 provider 和 username |
| `TenantMembership` | `TenantID`, `UserID`, `Role`, `State`, `DefaultTenant`, `CreatedAt`, `UpdatedAt` | `(TenantID, UserID)` 唯一；停用成员不能建立新会话 |
| `TenantRoleBinding` | `TenantID`, `UserID`, `Role` | 仅存受控角色名；权限由 Go 中的静态角色表展开 |
| `TenantResourceGrant` | `TenantID`, `ResourceKind`, `ResourceID`, `Access`, `GrantedBy`, `CreatedAt` | 仅用于平台共享资源的显式授权；`ResourceKind` 为受控枚举，不能任意字符串扩展 |
| `QuotaPolicy` | `TenantID`, `Dimension`, `HardLimit`, `Enabled`, `UpdatedBy`, `UpdatedAt` | `(TenantID, Dimension)` 唯一；限制值为非负整数/字节数 |
| `QuotaReservation` | `ID`, `TenantID`, `Dimension`, `Amount`, `OwnerKind`, `OwnerID`, `State`, `ExpiresAt`, `CreatedAt` | 状态为 `held|committed|released|expired`；同一 owner 只能有一个活动 reservation |
| `QuotaUsage` | `TenantID`, `Dimension`, `Used`, `Reserved`, `Version`, `UpdatedAt` | 按租户和维度维护增量计数，不能每次扫描全量资源 |
| `AuditEvent` | `ID`, `At`, `ActorUserID`, `ActorIdentityID`, `TenantID`, `Action`, `ResourceKind`, `ResourceID`, `RequestID`, `OutcomeCode`, `Params` | `Params` 只存具名、脱敏参数；不得记录 token、密码、密钥或完整请求体 |

`User` 继续保留现有密码、`Role`、`LocalAdmin` 字段作为兼容层。实施时新增 `Status`、`DisplayName` 等事实必须有独立迁移；不能把租户信息塞进 `User.Role` 或 JSON。

### 3.2 请求主体

拟新增 `internal/server/tenant/principal.go`：

```go
type Principal struct {
    UserID       uint
    IdentityID   uint
    AuthKind     AuthKind // session | platform_token | api_key | internal
    TenantID     uint
    TenantRole   string
    GlobalAdmin  bool
    LocalAdmin   bool
    TokenID      uint
    RequestID    string
}
```

`Principal` 在请求开始时生成，之后只读。没有 `TenantID` 的管理请求只能访问明确标记为 global 的路由；普通业务路由缺少 active tenant 一律返回稳定错误码 `TENANT_CONTEXT_REQUIRED`。

### 3.3 资源归属分类

资源分为四类：

1. **租户独占**：部署、实例生命周期记录、用户模型、模型文件引用、批处理、评测运行、推理 API 令牌、租户级 provider 凭据。
2. **平台共享事实**：节点、GPU、agent 连接、运行时探针、Victoria 指标与节点健康。默认不属于任何租户，租户通过 grant 获得可用范围。
3. **共享只读资源**：平台目录中的内置 inference model/spec、只读镜像目录。访问由显式 capability 或平台策略下发，租户不能修改。
4. **可转移资源**：模型、模型文件引用、存储和部署模板可以转移；运行中的实例、节点、审计事件和已完成评测不能直接转移。

现有表的归属策略：

| 现有实体 | 设计归属 |
| --- | --- |
| `Deployment` | 增加 `TenantID`；`Instance`、`InstanceEvent`、调度记录通过 deployment 归属，不重复写 owner |
| `Model` | 增加 `TenantID`；平台 catalog 的 `InferenceModel`/`InferenceSpecRow` 保持 platform-owned |
| `ModelFile` | 通过 `ModelID`/`StorageID` 解析租户；共享存储上的物理文件不因租户删除而误删 |
| `BatchFile`、`Batch`、`BatchMetadata` | 增加 `TenantID`，并保留 `UserID`/`APIKeyID` 作为调用来源 |
| `BenchmarkRun`、`BenchmarkPoint` | `BenchmarkRun` 增加 `TenantID`，point 通过 run 归属 |
| `APIKey`、`PlatformToken`、`ManagementSession` | 增加 `TenantID`；session 的 active tenant 在会话声明中绑定并可切换后重新签发 |
| `Provider`、`ProviderInstance`、provider bootstrap 记录 | provider 账号默认租户独占；平台管理员访问要审计 |
| `Storage` | 默认 platform-owned；租户独占存储用 `TenantID`，共享存储用显式 grant |
| `Node`、`GPU`、`TerminalSession` | 节点/GPU 为平台事实；terminal session 同时记录 active tenant 和实际 node grant |
| `ux.db`、`stats.db`、VictoriaMetrics/VictoriaLogs | 所有可归属记录增加 tenant 维度或在写入时绑定 tenant；无法归属的节点健康保持 platform scope |

## 4. 身份、登录和租户切换

### 4.1 本地登录

保留现有 `POST /api/v1/login`。认证成功后：

1. 查询用户的 active membership。
2. 只有一个有效 membership 时自动选中。
3. 多个 membership 时返回 `tenants[]` 和 `default_tenant_id`，不在服务端猜测用户意图。
4. 没有 membership 的普通用户返回 `TENANT_MEMBERSHIP_REQUIRED`；`LocalAdmin` 可以进入全局管理页并创建首个租户。

会话/JWT 增加 `tenant_id`、`membership_version`、`auth_kind`。成员停用、角色变更、租户挂起时递增版本并使旧会话在下一次请求失效或降级为只读，不能依赖浏览器缓存。

### 4.2 外部身份

OIDC 放在第二阶段，新增 `internal/server/identity/oidc` 叶子包和 `Identity` 绑定流程：

- 使用 issuer + subject 作为稳定主键，不用 email 作为身份主键。
- 首次登录只能进入预先允许的 tenant 或待审批状态，不能凭 email 自动加入租户。
- 账号合并、解绑和域名声明均要求本地管理员或租户管理员的显式操作并写审计。
- OIDC 不得关闭本地 break-glass 管理员。

SAML 不在第 9 项首期范围。

### 4.3 凭证语义

- `PlatformToken`：必须带一个 tenant scope；`read` 仍只能读，写 scope 不能越过 membership 权限。
- `APIKey`：保留 deployment scope，同时增加 tenant scope；解析后必须同时满足租户和部署授权。
- agent node token：继续是站点级节点注册凭证，不携带用户租户，不可用来调用管理 API。
- SSH 恢复凭据：平台/节点运维凭据，不作为租户凭证；通过 node grant 和管理员权限限制使用。
- AI 助手/MCP：从调用者 `Principal` 继承 tenant 和权限，工具不得接受一个更高权限的 tenant 参数覆盖它。

## 5. 授权模型

拟新增 `internal/server/tenant/permissions.go` 和 `internal/server/api/tenant_auth.go`。权限采用“资源 + 动作 + 范围”：

```text
tenant.read
tenant.manage_members
tenant.manage_roles
tenant.manage_quotas
resource.read
resource.create
resource.update
resource.delete
resource.transfer
node.use
node.manage
credential.manage
audit.read
```

角色首期固定为：

- `tenant_viewer`：读取租户资源和已授权节点。
- `tenant_operator`：创建/修改/删除模型、部署、批处理和评测；不能改成员和配额。
- `tenant_admin`：管理成员、角色、租户资源授权、凭据和配额。
- `platform_admin`：跨租户运维和全局设置；每次跨租户访问都记录审计。

授权判断顺序固定为：认证有效 → tenant active → membership 状态 → route action → 资源存在且归属/授权匹配 → 资源状态允许动作。跨租户默认 404（避免 ID 枚举）；平台管理员的显式跨租户接口才返回跨域资源。

UI 只消费 server 下发的 `actions` 和 `limits`；不能在 TS 中复制角色规则。所有 handler 只做解码、调用 service、按 ProductError 映射 HTTP 状态。

## 6. 配额和 reservation

### 6.1 首期维度

首期只做租户级硬配额：

- `gpu_cards`：租户占用的物理卡数。
- `gpu_memory_bytes`：dGPU/整卡调度账本中的租户显存上限。
- `instances`：非终态实例数。
- `deployments`：非删除部署数。
- `model_storage_bytes`：租户独占模型文件的有效字节数。
- `benchmark_gpus`：评测运行申请的 GPU 数。

并发请求和 RPM 继续沿用现有 API key admission 保护，不把它们伪装成租户商业配额；若以后需要租户级并发，另立 ADR。

### 6.2 状态机

创建/扩容路径在同一数据库事务中执行：

1. 读取 `QuotaPolicy` 和 `QuotaUsage`。
2. 计算资源变化，写入 `QuotaReservation(state=held)`。
3. 条件更新 `QuotaUsage.Reserved`，条件是 `Used + Reserved + Amount <= HardLimit`。
4. 写入业务资源。
5. 业务资源确认可运行后将 reservation 转为 `committed`，把 `Used` 增加并释放 `Reserved`。
6. 失败、取消或超时把 reservation 置为 `released`；启动时扫描过期 `held` 并释放。

缩容/删除先提交业务状态，再在同一事务减少 usage；agent 失败不会直接改配额事实，由 controller 的终态处理释放。任何重启恢复都按 reservation 状态重建，不扫描每个请求历史。

### 6.3 接入点

必须在以下 server service 入口接入 quota，不能只在 UI 或 controller 某个分支判断：

- deployment create/update replicas、GPU、显存和节点变更。
- instance create/start/wake。
- model file download/copy/eviction。
- benchmark admission。
- provider 租机产生新节点时的 GPU 计数。

每个入口都返回 `QUOTA_EXCEEDED`，参数包括 `tenant_id`（仅内部审计）、`dimension`、`limit`、`used`、`requested`、`available`；客户端显示本地化文本。

## 7. 存储和迁移方案

### 7.1 迁移顺序

迁移拆成独立 migration set，顺序固定：

1. 创建 `tenants`，插入一个不可删除的 `default` tenant。
2. 创建 identity/membership/role 表，把现有管理员和用户映射到 default tenant。
3. 给 tenant-owned 表增加 `tenant_id NOT NULL DEFAULT <default>`，回填并建立索引。
4. 创建 quota/audit/grant 表和版本 marker。
5. 迁移 platform token、API key、management session 的 tenant scope。
6. 清理 default 值约束：新写入必须显式 tenant，只有 platform-owned 表允许零 tenant。

每一步都有独立 marker，重复执行不产生第二个 default tenant；中途失败通过事务回滚。迁移启动前检查旧的 cluster/dqlite 标记，继续使用现有 `ErrClusterMember` 门禁。

### 7.2 历史数据判定

当前 `Deployment`、`Model`、`Provider` 等缺少 owner 的历史行只能在以下情况回填 default tenant：数据库中只有一个站点、没有互不信任主体记录、且所有关联 `UserID` 都可唯一映射。否则迁移标记为 `unknown` 并拒绝进入多租户模式，管理员必须先完成归属确认。

迁移测试必须包含：空库、已有单用户库、已有多用户库、重复执行、中途错误回滚、旧 schema 读取、未知归属阻断、cluster member 拒绝。

## 8. API、UI、CLI 和助手契约

### 8.1 管理 API

拟增加的接口：

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| `GET` | `/api/v1/tenants` | 列出当前主体可见租户 |
| `POST` | `/api/v1/tenants` | 创建租户（platform admin） |
| `POST` | `/api/v1/tenant/switch` | 校验 membership 并签发 active tenant 会话 |
| `GET` | `/api/v1/tenants/{id}/members` | 成员列表 |
| `POST`/`PATCH`/`DELETE` | `/api/v1/tenants/{id}/members` | 邀请、改角色、停用成员 |
| `GET`/`PUT` | `/api/v1/tenants/{id}/quotas` | 查询和修改配额 |
| `GET` | `/api/v1/tenants/{id}/grants` | 资源共享授权列表 |
| `POST`/`DELETE` | `/api/v1/tenants/{id}/grants` | 创建/撤销共享授权 |
| `POST` | `/api/v1/resources/{kind}/{id}/transfer` | 发起资源转移 |
| `POST` | `/api/v1/transfers/{id}/confirm` | 目标租户确认转移 |
| `GET` | `/api/v1/audit/events` | 按 tenant、actor、action、时间分页查询审计 |

所有 DTO 用字面 wire JSON 测试；新增路由必须更新 route inventory，覆盖 401、403、404、405、成功、跨租户拒绝和过期 session。

### 8.2 UI

新增租户选择器、成员页、角色页、配额页、授权页和审计页。组件只根据 server 下发的 `actions`、`limits`、`tenant_options` 渲染；必须覆盖 loading、empty、error、success、键盘切换和切换后列表清空/重载。

### 8.3 CLI、AI 助手和 MCP

- CLI 的每个租户资源命令增加 `--tenant <slug|id>`；未指定时使用配置文件中的 active tenant，禁止默选“第一个租户”。
- AI 助手工具参数不能接受任意 `tenant_id`；工具上下文从请求认证中继承，跨租户只能调用显式的 platform-admin 工具。
- MCP 的读写工具在调用前检查 `Principal`，工具错误使用同一套 ProductError code。

## 9. 审计、安全和可观测性

审计动作至少包括：登录成功/失败、身份绑定/解绑、成员邀请/停用/恢复、角色变更、租户挂起/恢复、资源创建/删除/转移、配额修改、凭据创建/撤销、平台管理员跨租户访问、授权拒绝和配额拒绝。

每条事件包含 actor、tenant、resource、request/correlation ID、结果 code 和最小参数。禁止写入密码、token、provider key、SSH 私钥、完整 prompt、文件内容和完整 URL query secret。

指标按受控枚举标签记录：`tenant_auth_denied_total`、`tenant_quota_rejected_total`、`tenant_resource_transfer_total`。不能把 tenant slug、用户输入、资源 ID 直接作为高基数标签；详细数据留在审计表或日志。

## 10. 分阶段实施计划

### 阶段 0：盘点与门禁

**文件：** `docs/adr/0103-tenant-identity-and-resource-governance.md`、`docs/dev/testing.md`、新增 `internal/server/tenant/ownership_inventory.go` 测试清单。

- [ ] 固定产品决策 1–10，并将已确认内容写回 ADR frontmatter。
- [ ] 枚举所有 store entity、API route、SSE、文件、统计和日志入口，形成资源归属矩阵。
- [ ] 增加静态检查，禁止新 handler 直接读取 tenant-owned 表而不带 scope。
- [ ] 先写跨租户 IDOR、缓存污染和流式连接隔离的失败测试。

### 阶段 1：schema、账号和 membership

**文件：** `internal/server/store/entities_tenant.go`、`internal/server/store/migration_tenant.go`、`internal/server/store/tenant_migration_test.go`、`internal/server/tenant/accounts.go`。

- [ ] 创建 tenant/identity/membership/role 表和索引。
- [ ] 实现 default tenant 回填、未知归属阻断、marker、幂等和事务回滚。
- [ ] 将现有本地用户映射到 membership，保持 `reset-password` 和 LocalAdmin。
- [ ] 测试空库、旧库、重复迁移、回滚和 cluster member 门禁。

### 阶段 2：请求上下文与授权中间层

**文件：** `internal/server/tenant/principal.go`、`internal/server/tenant/permissions.go`、`internal/server/api/tenant_auth.go`、`internal/server/api/auth.go`。

- [ ] 解析 session/platform token/API key 的 tenant scope。
- [ ] 实现 active tenant switch、membership version 和失效会话。
- [ ] 将 route action 接入现有管理鉴权链，统一产生 `TENANT_CONTEXT_REQUIRED`、`TENANT_ACCESS_DENIED`、`TENANT_MEMBERSHIP_REQUIRED`。
- [ ] 测试角色矩阵、过期/停用 membership、平台管理员显式跨租户访问和默认拒绝。

### 阶段 3：资源归属和 API 隔离

**文件：** `internal/server/store/entities_*.go`、`internal/server/store/tenant_scope.go`、`internal/server/deployment/*`、`internal/server/api/*`。

- [ ] 给 tenant-owned 资源增加 `TenantID` 并建立 `(tenant_id, id)`/列表索引。
- [ ] 把部署、模型、批处理、评测、provider、token、session 的读写收敛到 scoped store 方法。
- [ ] 让实例、事件、日志、文件下载、统计和 SSE 通过父资源解析 tenant，禁止只按裸 ID 查询。
- [ ] 对共享节点/GPU/存储建立显式 grant，并在调度入口检查 `node.use`。
- [ ] 每条资源路由补成功、404、跨租户 404、写拒绝和缓存隔离测试。

### 阶段 4：配额 reservation

**文件：** `internal/server/quota/entities.go`、`internal/server/quota/service.go`、`internal/server/quota/quota_test.go`、`internal/server/deployment/*`、`internal/server/benchmark/*`、`internal/server/model/*`。

- [ ] 实现维度、usage、reservation 状态机和过期回收。
- [ ] 接入 deployment/instance/model/benchmark/provider 的关键写路径。
- [ ] 用并发测试证明两个创建请求不能共同越过硬上限；失败和取消必须释放 reservation。
- [ ] 增加 `QUOTA_EXCEEDED` DTO、en/zh 文案和 UI 展示。
- [ ] 用 200 节点 churn 和 3000 实例规模检查没有每请求全量扫描资源。

### 阶段 5：OIDC、成员管理和 UI

**文件：** `internal/server/identity/oidc/*`、`internal/server/api/tenant_members.go`、`ui/src/pages/tenants/*`、`ui/src/api/tenants.ts`、`ui/tests/tenants*.test.tsx`。

- [ ] 接入 issuer/subject 校验、绑定、解绑和审批状态。
- [ ] 完成成员、角色、租户切换、配额、grant 和审计页面。
- [ ] RTL 覆盖可见文本/角色、键盘切换、loading/empty/error/success。
- [ ] 浏览器 E2E 覆盖登录→切换租户→资源隔离→成员停用→旧会话拒绝。

### 阶段 6：助手、CLI、审计和最终验收

**文件：** `cmd/aiseed/*`、`internal/server/aihelper/*`、`internal/server/mcp/*`、`internal/server/audit/*`、`test/e2e/*`、`docs/reference/api.md`。

- [ ] CLI、助手和 MCP 继承 active tenant 与原权限，加入越权负例。
- [ ] 审计分页、脱敏、保留策略和跨租户管理员访问记录完成。
- [ ] 重新生成 API 文档，更新 route inventory、错误码文案和支持文档。
- [ ] 完整执行 `make test`、`make test-l2`、`make test-l3`，并按规约记录真实运行与跳过项。
- [ ] 运行相关包 `go test -race -timeout 40m`、`go vet`、`git diff --check`，再做两租户端到端验收。

## 11. 验收矩阵

完成第 9 项必须同时满足：

| 场景 | 断言 |
| --- | --- |
| 两租户同名模型/部署 | 列表、详情、更新、删除互不可见；裸 ID 返回 404 |
| 成员角色变更 | 新请求按新角色生效，旧 session 按版本失效或降级 |
| 节点共享 | 只有 grant 允许的租户能调度；撤销 grant 不影响已记录的历史事实 |
| 文件/日志/指标/统计 | 下载、tail、SSE、ux/stats/Victoria 查询均带 tenant scope |
| API key/platform token | token 不能跨 tenant；撤销、过期、暂停和 scope 组合保持现有语义 |
| 并发配额 | reservation 防止超配；失败、取消、超时、重启恢复不泄漏 usage |
| 资源转移 | 双方确认、事务原子、失败回滚、审计完整；运行中实例不能半迁移 |
| 平台管理员 | 能通过显式接口跨租户，所有读取和写入有审计；普通路由不自动扩大权限 |
| 助手/MCP/CLI | 继承调用者 tenant 和权限，无法通过参数绕过 |
| 历史迁移 | 单租户旧库平滑进入 default；无法判定归属的库安全阻断 |

## 12. 回滚和发布策略

每个阶段独立提交并可单独回滚。schema migration 只能向前兼容，down 迁移只在测试数据库验证；生产回滚通过旧二进制读取兼容列和 feature gate，不直接删除 tenant 数据。启用多租户前先以只读审计模式运行归属检查，确认没有 unknown rows、孤立 grant、负 usage 或未带 tenant 的新写入。

在用户确认第 9 项前，本计划保持为设计文档；不得按这些路径创建实体、迁移、路由或 UI。
