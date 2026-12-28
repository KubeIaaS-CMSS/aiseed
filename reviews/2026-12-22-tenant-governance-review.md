# 代码评审意见：第 9 项「租户、账号与资源治理」未提交改动

## 0. 交接说明（请先读）

- 仓库路径：`<repo>`（**不是** `<workspace>`，后者是空目录）
- 基线：分支 `main`，HEAD `0e3054c`
- 未提交范围：632 个已修改文件 + 70 个未跟踪文件，diff `+4766 / -2680`
- 主题：ADR 0103「租户、账号与资源治理」首期实现（多租户隔离），横跨
  `api / store / deployment / controller / proxy / planning` + 9 个 `migrate*TenantScope` 迁移
- 本评审为**只读**：未拉取远程、未修改任何代码、未提交
- 评审方式：两遍。第一遍按「鉴权边界 → 数据隔离 → 配额/授权 → 编译与测试」分层；
  第二遍换角度扫「节点/存储/终端/评测/批处理/AI 的租户视图 + 授权中间件盲区 + 后台旁路」。
- 已确认：`git diff --check` 干净；`go build ./internal/... ./cmd/...` 通过。
- 下面所有行号已逐条复核，在上述基线上有效；改动后请以函数名定位。

## 1. 结论摘要

**不建议提交验收。** 存在 **4 处跨租户写/调用缺口（P0）**、**2 处信息泄露/语义不一致（P1）**、
**6 项一致性与产品化缺口（P2）**。

根因是同一类：**租户边界只在 API 层部分落地，service / controller / proxy 层的旁路没有跟上。**
API 层已普遍使用 `deploymentForRequest` / `modelForRequest` / `nodeForRequest` / `storageForRequest`，
但下游 service 与数据面存在未接线的旧路径，把上层校验绕过了。

同时要说明：**鉴权主干设计是扎实的**（见第 5 节），问题集中在「旁路漏接」，不是架构选型错误。
修复量比问题数量看起来小——多处已有现成的租户上下文接线，只是没被调用。

---

## 2. P0 — 跨租户读写/调用（必须修）

### P0-1 部署生命周期 service 无租户校验

- **位置**：`internal/server/deployment/lifecycle.go:41` `CheckLifecycle(id uint, action string)`
  → `s.d.Store.GetDeployment(id)`（无 tenant 谓词）；`Lifecycle` 内所有写
  （`StartDeployment` / `SetDeploymentState` / `RequestRollingRestart` / `RestartDeploymentNow`）
  也只按 ID 执行。
- **影响**：`POST /deployments/{id}/start|stop|restart`、`POST /deployments/{id}`（delete）
  及 `/deployments/batch/*`（含 batch delete）。任意租户凭 ID 即可操作其他租户部署。
  API 层已有 49 处改用 `deploymentForRequest`，但这条 service 路径漏了。
- **现成接线**：`deployment.Service` 已有 `Deps.TenantID func(context.Context) uint`，
  且在 `api/deployments_usecase.go:26` 已注入 `requestTenantID`；`s.tenantID(ctx)` 已在包内使用。
- **修复方向**：
  1. 在 `deployment/service.go` 增加与既有 `modelForTenant` 对称的 helper：
     ```go
     func (s *Service) deploymentForTenant(ctx context.Context, id uint) (*store.Deployment, error) {
         if tenantID := s.tenantID(ctx); tenantID != 0 {
             return s.d.Store.GetDeploymentForTenant(id, tenantID)
         }
         return s.d.Store.GetDeployment(id)
     }
     ```
     （`tenantID == 0` 分支仅用于兼容现有单测 fixture；生产路径租户 ID 恒非零。）
  2. `CheckLifecycle` 签名改为 `CheckLifecycle(ctx context.Context, id uint, action string)`，
     首行改调 `s.deploymentForTenant(ctx, id)`。
  3. `Lifecycle` 改调 `s.CheckLifecycle(ctx, id, action)`；`ActionRestart` 分支里重新读状态的
     `s.d.Store.GetDeployment(id)` 一并改为 `s.deploymentForTenant(ctx, id)`，
     避免错误路径泄露他租户部署状态。`BatchLifecycle` 已透传 ctx，无需改签名。
  4. 调用点：`api/resource_batch.go:217` 传 `r.Context()`；`api/deployments.go:123` 同步；
     `api/deployments_lifecycle.go` 无需改签名。
- **为什么够用**：`CheckLifecycle` 是 `Lifecycle` 的唯一准入，改它即同时覆盖
  start/stop/restart/delete 与 `/deployments/batch/*`。TOCTOU 窗口极小（平台无「改部署归属租户」接口）。
  若要严格，可在 store 的 `StartDeployment` / `SetDeploymentState` 补 `tenant_id` 谓词作为第二阶段加固，不必阻塞本轮。

### P0-2 模型批量删除无租户校验

- **位置**：
  - `internal/server/api/resource_batch.go:75` `modelBatchIDs` 的 filter 分支调 `a.d.Store.ListModels()`（全租户）
  - `internal/server/deployment/batch_models.go:31,48`
    `CheckModelRegistrationDeletion` / `DeleteModelRegistration` 直接调 `GetModel` / `DeleteModel`
  - `internal/server/api/resource_batch.go:173,190` 两个调用点
- **影响**：`/models/batch/delete`（租户管理员权限）可跨租户删除模型。
- **现成接线**：`api/models.go:408` 已有 `modelsForRequest(ctx)`；`deployment` 包内已有 `modelForTenant`；
  `store` 已有 `GetModelForTenant`。
- **修复方向**：
  1. filter 分支：`a.d.Store.ListModels()` → `a.modelsForRequest(r.Context())`。
  2. `CheckModelRegistrationDeletion(ctx, id)`：先 `s.modelForTenant(id, s.tenantID(ctx))` 校验归属，
     再调 `CheckDeleteModel(id)`；预览项的 `item.Name` 用租户内查到的 model。
  3. `DeleteModelRegistration(ctx, id)`：先校验归属，再 `s.d.Store.DeleteModel(id)`。
  4. `BatchDeleteModelRegistrations(ctx, ids)` 透传 ctx。
  5. store 层补一对显式租户方法消除 check→delete 之间的 TOCTOU：
     - `CheckDeleteModelForTenant(id, tenantID)`：先 `GetModelForTenant`，再沿用 `checkDeleteModel`
     - `DeleteModelWithStoppedDeploymentsForTenant(id, tenantID, ids)`：在
       `related_deletion.go:183` 的 `tx.Select("id").First(&Model{}, id)` 与 `:187` 的部署查询都加
       `tenant_id = ?`，事务体其余不变；`DeleteModel` 保留为 `ForTenant(..., 0, ...)` 的薄封装供后台/fixture 用。

### P0-3 数据面：不受限 API key 可命中其他租户部署

- **位置**：
  - `internal/server/proxy/key_scope.go:14` `withKeyScope` 仅在 `identity.Restricted == true` 时写入上下文
  - `internal/server/proxy/route_select.go:75` 仅在 `scope != nil && scope.TenantID != 0` 时按租户查表，
    否则走全局路由快照 `p.routes.snapshot(modelName)`，其 `allowed` 在 `scope == nil` 时恒真
  - `internal/server/proxy/inprocess.go:132`、`internal/server/proxy/proxy.go:383` 是两个注入点
- **影响**：不受限 API key 虽然在 `admitAPIKey` 已被强制 `TenantID != 0`，但请求里 `scope == nil`，
  路由选择仍走全局表 → 可命中其他租户的同名 served deployment。
- **关键佐证（证明租户边界本就是设计意图）**：`GET /v1/models` 走 `servedNamesForIdentity(identity)`
  → `identity.AllowsDeployment(dep)`，而 `store.APIKeyIdentity.AllowsDeployment` **已经包含**
  `i.TenantID != 0 && d.TenantID != i.TenantID`。也就是说模型列表已隔离，但同一个 key 发起推理时却不隔离。
- **修复方向**：
  1. 让 `withKeyScope` 对所有已解析 key 都写入身份，不再以 `Restricted` 为条件：
     ```go
     func withKeyScope(ctx context.Context, identity store.APIKeyIdentity) context.Context {
         if identity.TenantID == 0 && !identity.Restricted {
             return ctx // 开放访问 / 未鉴权入口，保持旧行为
         }
         return context.WithValue(ctx, keyScopeKey{}, &identity)
     }
     ```
     这样 `keyScopeFrom(ctx)` 对不受限 key 也非 nil，`AllowsDeployment` 会因 `!Restricted`
     放行本租户全部门署、拒绝他租户部署。
  2. `route_select.go:75` 的分支保留，但 `else` 只应服务开放访问 / 单测无身份场景；
     所有 API key 请求都必须走 `DeploymentsByServedNameForTenant`。
  3. `selectFixedDeployment(ctx, id, ...)` 补一道 `if scope := keyScopeFrom(ctx); scope != nil && !scope.AllowsDeployment(dep) { refuse(...) }`
     （现在只调 `scope.Allows(id)`，不检查租户）；同时补 `dep == nil` 判空。
  4. 配套子项：`/playground/v1/*` 由 `withClaims` 注入 session claims，不经过 `identifyKey`
     （`uxrecord.Caller.TenantID == 0`）。若要与 P1-1 的 playground 列表一致地隔离，
     需把 session 的 `TenantID` 注入 `uxrecord.Caller` 或单独 context key，否则 playground
     页面调用 `/playground/v1/*` 仍可触达他租户部署。

### P0-4 节点级操作绕过节点授权（可跨租户触发传输）

- **位置**：`nodeGrantContext`（`internal/server/api/nodes_list.go:413`）**只对 `/nodes/*` 路径生效**，
  而下列在路径里带节点 UUID 的操作完全没走授权：

  | 路由 | handler | 缺失 |
  |---|---|---|
  | `POST /models/{id}/nodes/{uuid}/sync` | `api/models.go:249` | 无 `nodeForRequest`、无 `modelForRequest` |
  | `POST /models/{id}/nodes/{uuid}/sync/probe` | `api/models.go:277` | 同上 |
  | `POST /models/{id}/nodes/{uuid}/sync/cancel` | `api/models.go:297` | 同上 |
  | `POST /models/{id}/nodes/{uuid}/cache/retry` | `api/model_cache_retry.go:16` | 直接 `NodeByUUID`，model id 也未校验 |
  | `POST /images/{id}/nodes/{uuid}/sync\|probe\|retry\|cancel` | `api/images_nodes.go:14,18,48,109` | 无节点授权（`nodeIDOf` 只做 UUID→ID 转换） |

- **下游补不上**：`controller` 生产代码中 tenant / grant 检查为 **0 处**
  （`ModelTransfers.Sync/Probe/Cancel` 直接透传 modelID + nodeUUID）。
- **影响**：这些路由都不是 `managementAdmin`，任意已登录租户用户即可对他人节点发起
  模型/镜像传输、探测与取消（写 `ModelFile` / 传输行、触发节点 RPC）。
- **正确范式**：`evictModelNode`（`api/models_storage.go:277`）——
  `modelForRequest` + `nodeForRequest(..., GrantActionManage)`。
- **修复方向**：8 个 handler 统一补上述两步；同时把 `nodeGrantContext` 从「路径嗅探」
  改为显式清单（见 P2-6），中间件只做兜底而非主防线。

---

## 3. P1 — 跨租户信息泄露 / 语义不一致

### P1-1 `GET /api/v1/playground/models` 泄露全租户部署与模型元数据

- **位置**：`internal/server/api/playground.go:22`（`a.d.Store.ListDeployments()`）、
  `:61`（`GetModel()`）
- **影响**：返回所有租户的 served name、DeploymentID、TemplateID、模型上下文长度/模态、优先级等。
- **修复方向**：改用已存在的租户内变体 `ListDeploymentsForTenant` / `GetModelForTenant`
  （`api/models.go:408` 的 `modelsForRequest` 也可复用）。属典型「漏改」，无设计争议。

### P1-2 授权动作解码不一致 → 「列表可见、详情 404」

同一个 grant 在不同读取路径用了两套判定：

- **严格**（`grantHasAction`，必须显式声明）：`TenantHasResourceAction`
  （`store/resource_grants.go:249`，被 `nodeGrantContext` / `nodeForRequest` / 终端使用）、
  `tenantGPUQuery`（`store/ai_scope.go:52`）、`NodesByUUIDForTenant`（`store/fleet_nodes.go:191`）
- **含蕴含**（`grantAllowsAction`，use/manage 蕴含 read）：`resourceIDsForTenantAction`
  （`store/resource_grant_scope.go:22`，被 `/nodes` 列表、Kube/Slurm 集群视图使用）、
  `applyTenantGPUGrants`（`store/resource_grants.go:105`）

**结果**：只授予 `use` 的租户能在 `GET /nodes` 看到节点，但 `GET /nodes/{uuid}` 及其全部子资源返回 404，
AI 助手的 GPU 清单（`OnlineGPUGroupsForTenant`）也更窄。

**方向偏严，不是越权**——但这是最容易在后续「修宽松一点」时变成越权的地方。
**修复方向**：统一到一个函数，并在 ADR 里写死蕴含规则（read 是否被 use/manage 蕴含）。

---

## 4. P2 — 一致性 / 产品化 / 可维护性

1. **审计未成体系**：全仓仅 10 处 `AppendAuditEvent`，多为 `_ =` 忽略错误。登录、租户切换、
   凭证签发、批量删除、平台跨租户访问均无审计。ADR 0103 要求的
   「平台管理员独立平台能力 + 专用接口 + 访问原因 + 审计」目前没有实现。
2. **fail-open 隐患**：`store/quota.go:65` `ReserveTenantResources` 在 `tenantID == 0` 时静默返回 nil。
   生产路由有 `tenantContext` 兜底，但 store 层静默跳过容易掩盖调用方遗漏。
   建议直接返回 `ErrTenantContextRequired`。
3. **兼容兜底与 ADR 冲突**：`api/models.go:392-416` 的 `modelForRequest` / `deploymentForRequest` /
   `modelsForRequest` 在 `tenantID == 0` 时回退无租户查询。生产路由安全，但 ADR 明确拒绝
   「读写兜底」；建议改为强制非零，防止将来漏挂中间件时静默降级成「假隔离」。
4. **GPU grant 语义**：`store/resource_grants.go:105` 的 `explicit` 集合未排除已过期/撤销 grant。
   节点一旦有过显式 GPU grant，过期后会永久收紧到空卡集。若是刻意 fail-closed 请在代码注释
   与 ADR 写明；否则应只统计有效历史。
5. **硬配额结构齐备但未产品化**：
   - `SetTenantQuota` **没有任何 API 路由**——管理员无法在产品里配置配额，「租户级硬配额」目前不可交付
   - `TenantQuotaReservation.ExpiresAt`（`store/entities_quota.go:47`）从不写入、也没有回收任务；
     预留一旦泄漏就永久占用配额
   - `TenantQuotaUsage.Reserved` 与 `QuotaReservationReserved` 状态从未被使用——预留直接计入
     `running`（`store/quota.go:108`），ADR 提到的「待定占用」没有落地
   - `clause.Locking{Strength:"UPDATE"}`（`store/quota.go:95`）在 SQLite 上无效；
     并发首次创建 usage 行会撞 `idx_tenant_quota_usage` 唯一索引而报错
     （不是静默超卖，但需要重试语义）
6. **`nodeGrantContext` 靠路径嗅探，容易漏挂**：它对 `parts[1] == "facets"`、`install`、`precheck`
   以及 `nodeAdminOnlyPath` 白名单**直接放行**，并且只识别 `/nodes/` 前缀。P0-4 那 8 个路由就是典型漏网。
   建议节点 UUID 的授权收敛到一个显式 helper（`nodeForRequest`）并在路由注册处强制调用。

---

## 5. 已确认做得好的部分（**不要动**）

- **鉴权中间件链**：`managementAuth → managementTenantSelected → tenantContext` 与
  `requireManagementAdmin` 联动；选择会话只能碰 5 个自服务路由；Bearer 的 tenant 与
  membership version 与持久化会话精确匹配。
- **会话切换**：`SwitchManagementSession` 同事务插入新会话并撤销源会话，保留绝对截止时间。
- **迁移**：空库整列表原子事务；`checkTenantDatabase` 只读预检拒绝旧单租户库；
  9 个 `migrate*TenantScope` 全部调用 `requireTenantOwnedRows`。
- **终端**：`/nodes/{uuid}/terminal` 是 `managementAdmin` + `GrantActionTerminal` +
  `authorizeContainerTerminal`（经 `GetDeploymentForTenant` 复核容器归属），`TerminalSessionsForTenant` 也在。
- **存储 / 评测 / 平台令牌 / 批处理**：分别走 `storageForRequest`、`GetBenchmarkRunForTenant`、
  `RenewPlatformTokenForTenant` / `DeletePlatformTokenForTenant`、`batchCaller{TenantID}`。
- **AI 配置**：列表 / 默认 / 按 ID / 更新 / 删除 + 平台模型图片输入全部按租户解析。
- **实例归属**：不新增可篡改的租户列，而是经 deployment 推导（`InstanceByUUIDForTenant`），设计干净。
- **grant 有效期过滤**：`valid_from` / `valid_until` / `status` 在各读取路径写法一致。
- **静态扫描**：全仓「接收 `tenantID` 参数但函数体未使用 tenant 条件」的函数为 **0 处**；
  新增 UI 代码无 `dangerouslySetInnerHTML`、无裸 SQL 拼接、无硬编码密钥；
  新增代码无遗留 TODO/FIXME/绕过标记。

---

## 6. 修复原则与建议顺序

**原则**

1. **租户边界下沉到 service / proxy / controller 层，不靠每个 handler 各自记得查一次。**
   本轮 P0-1 / P0-2 / P0-4 都属此类。避免继续在 handler 逐个补——会持续漏。
2. **复用已有接线，不新造机制**：`Deps.TenantID` + `s.tenantID(ctx)`、`store.APIKeyIdentity.AllowsDeployment`、
   `uxrecord.Caller.TenantID`、`...ForTenant` 系列 store 方法都已在。
3. **单测兼容**：`Deps.TenantID == nil` 或 `Caller.TenantID == 0` 时保持旧的单租户行为，
   不破坏现有 fixture；生产路径租户 ID 恒非零。
4. **先写负例测试再改代码**（此时应 RED，确认能复现缺口），避免「改完看起来对」。

**顺序**

1. 先补 4 组跨租户负例测试（A/B 两租户）。
2. 按 P0-1 → P0-2 → P0-3 → P0-4 → P1-1 修，每组跑定向包：
   ```bash
   go test ./internal/server/deployment/... ./internal/server/api/... \
           ./internal/server/proxy/... ./internal/server/store/...
   ```
3. 再处理 P1-2（统一 grant 解码）与其余 P2。
4. 全量门禁：
   ```bash
   go build ./internal/... ./cmd/...
   go vet ./internal/... ./cmd/...
   ```

**负例测试要点**

- P0-1：租户 A/B 各一个 active deployment；用 A 的 ctx 对 B 的 ID 执行
  `Lifecycle(start/stop/restart/delete)` 与 `BatchLifecycle`，
  断言全部 `store.ErrNotFound` 且 B 的 `State` / `DesiredState` 未变。
- P0-2：租户 A/B 各一个未被引用的 model；A 的管理员提交 `{"ids":[modelB.ID]}` 及按 filter 命中 B 的模型，
  断言 preview 为 `ineligible` 且删除后 B 的模型仍存在；同租户正向用例仍可删除。
- P0-3：租户 A/B 各注册同名 `served_name` 的 active deployment 并配运行实例；
  用 A 的**不受限** key 请求 `/v1/chat/completions`，断言只命中 A 的 deployment，
  且与 `/v1/models` 结果一致；B 独享名称对 A 返回 `model_not_found` / `model_access_denied`；
  另测 `WithDeploymentID` 固定到 B 的 ID 时被拒绝。
- P0-4：A 租户用户对 B 的节点 UUID 调用 8 个模型/镜像同步路由，断言 404/403，
  且未产生 `ModelFile` / 传输行、未触发节点 RPC。

---

## 7. 边界与提醒

- **开放访问（`inferenceOpenAccess`）没有租户身份**：`identifyKey` 在该路径返回空 `Caller` /
  空 `APIKeyIdentity`。如果产品要求「开放访问只服务默认租户」，需要显式定义默认租户边界；
  否则它天然是跨租户的，P0-3 方案不覆盖这一路径。
- **审计与平台跨租户接口**不在本轮 P0 范围内：修完 4 处 P0 后隔离性闭环，但 ADR 0103 要求的
  「平台管理员跨租户专用接口 + 访问原因 + 审计」仍未落地，属首期未完成范围，不要与 P0 混为一谈。
- **不要把「评审没发现更多 bug」理解成「可以整体验收」**：ADR 0103 自述「实施中（首期尚未完成验收）」，
  L2 / L3 / 浏览器主线 / 云端环境都还没跑。本地只跑过定向包与编译，不要把定向通过当整体验收。
- **环境提示**：此前 1–8 项的 L2 曾因远端云主机 `/tmp` 磁盘不足（低于安装器 2 GiB 硬检查，
  见 `internal/server/selfinstall/preflight.go` 的 `minFreeBytes = 2 << 30`）失败；
  跑 L2/L3 前先确认远端临时目录空间。
- **第 9 项在用户明确确认前不要扩展范围**：ADR 0103 状态为「提议中，等待用户确认后方可实施」，
  当前工作树是首期实现；实施计划明确写「本计划不授权实施第 9 项」以外的内容。
