# 代码评审意见：第 9 项「租户、账号与资源治理」未提交改动（2026-12-25 复审）

## 0. 交接说明（请先读）

- 仓库路径：`<repo>`（**不是** `<workspace>`，后者是空工作区）
- 基线：分支 `main`，HEAD `0e3054c`（`docs: finalize multi-tenant ADR design`），无暂存内容
- 未提交范围：1060 项状态变更（957 个已修改 + 103 个未跟踪），diff `+12134 / -4873`
- 主题：ADR 0103「租户、账号与资源治理」首期实现，含 15 个新迁移（266–280）、
  租户身份/成员/角色/grant/配额/审计、全平台读取范围改造，以及一次大文件拆分
- 本评审为**只读**：未拉取远程、未修改任何代码、未执行测试
- 与上一份评审的关系：`reviews/2026-12-22-tenant-governance-review.md` 基于 632 文件的较早快照。
  本轮是当前快照的独立复审；**上轮 P0-1 经核实仍未闭环**（见 P0-1），其余上轮项请实现方自行对照关闭证据。
- 下面所有行号已逐条复核，在上述基线上有效；改动后请以函数名定位。

---

## 1. 结论摘要

**不建议提交验收。** 当前存在 **2 处 P0（跨租户写绕过 / 配额与授权静默放行）**、
**3 处 P1（并发一致性、迁移豁免、平台目录可见性）**、**5 处 P2（工程化与门禁）**。

**两个必须传达给实现方的判断：**

1. 鉴权主干和空库策略是扎实的——空库单事务初始化、旧单租户库明确拒绝
   （`checkTenantDatabase`）、平台管理员独立能力 + 访问原因 + `platform.*` 审计都已成形。
2. 问题集中在**基层 service / store 的兜底分支**：`tenantID == 0` 在公共 API 里既表示
   "缺上下文"又表示"内部兼容跳过隔离"，加上生命周期 service 未接租户谓词，形成可绕过的口子。

ADR 0103 自身状态为「实施中（首期尚未完成验收）」，本评审结论与该状态一致。

---

## 2. P0 — 必须修

### P0-1 部署生命周期 service 无租户校验（上轮 P0-1 未闭环）

- **位置**：
  - `internal/server/deployment/lifecycle.go:41` `CheckLifecycle(id uint, action string)` →
    `s.d.Store.GetDeployment(id)`（无 tenant 谓词）
  - `internal/server/deployment/lifecycle.go:75` `Lifecycle()` 调用 `CheckLifecycle(id, action)`
  - `internal/server/api/resource_batch.go:217` `batchDeploymentAction` 的 preview 路径调用
    `service.CheckLifecycle(id, action)`
  - `internal/server/api/resource_batch.go:90-92` `deploymentBatchIDs`：当 `req.Filter == nil` 时
    直接 `return deployment.BatchSelectionIDs(req.IDs)`，**显式 ID 路径完全不经过租户过滤**
- **影响**：租户 A 提交 `{"ids":[租户 B 的 deployment ID]}` 调用 `/deployments/batch/start|stop|restart|delete`
  及其 preview，可读取 B 的部署名称/状态并操作 B 的部署。API 层已有 49 处改用
  `deploymentForRequest`，`api/deployments.go` 等单条路由也已收紧，但这条 service 路径漏了。
- **现成接线**：`deployment.Service` 已有 `Deps.TenantID func(context.Context) uint`，
  且 `s.tenantID(ctx)` 已在包内使用；store 侧已有 `GetDeploymentForTenant(id, tenantID)`
  （见 `api/models.go:506`、`api/terminal.go:567` 等）。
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
     `tenantID == 0` 仅用于单测 fixture；生产路径租户 ID 恒非零。
  2. `CheckLifecycle` 签名改为 `CheckLifecycle(ctx context.Context, id uint, action string)`，
     首行改调 `s.deploymentForTenant(ctx, id)`；`Lifecycle` 内 `:75` 同步传 ctx。
  3. `api/resource_batch.go:217` 传 `r.Context()`；`BatchLifecycle` 已透传 ctx，无需改签名。
  4. 更稳妥的做法是在 `deploymentBatchIDs` 对显式 IDs 也做一次租户归属校验，
     让 preview 与实际执行都不泄露他租户名称。
- **负例测试要点**：租户 A/B 各一个 active deployment；用 A 的管理员提交
  `{"ids":[depB.ID]}` 调四个 batch action 及 preview，断言全部 `store.ErrNotFound`
  或 `ineligible`，且 B 的 `State` / `DesiredState` 未变、preview 不含 B 的名称。

### P0-2 公共 store API 在 `tenantID == 0` 时静默放行

- **规模**：全仓 147 处 `tenantID == 0 / TenantID == 0` 判断。多数是规范的
  `ErrTenantContextRequired` 拒绝（如 `store/models.go:47,242`、`store/terminal.go:169`、
  `store/audit.go:181`、`api/list_rows.go:35`、`api/apikeys.go:76`），但以下是静默放行：
  - `internal/server/store/quota.go:91` `ReserveTenantResources`：
    `if tenantID == 0 || resourceID == 0 { return nil }`
  - `internal/server/store/quota.go:107` `ReserveTenantResourcesPending`：同上
  - `internal/server/store/resource_grants.go:72` `applyTenantGPUGrants`：
    `if tenantID == 0 || len(nodes) == 0 { return nil }`
  - `internal/server/app/monitor_requests.go:170`、`internal/server/analytics/analytics.go:68`：
    返回 `nil, nil`
- **影响**：与 ADR 0103 的 `rejected` 条款「拒绝为旧部署、节点和凭证保留隐式默认租户、
  自动授权或读写兜底」直接冲突。任何漏传 context 的后台 worker 会静默跳过硬配额或
  GPU grant 过滤，且不产生任何错误或日志——这正是多租户系统最难排查的一类越权。
- **修复方向**：
  1. 把"内部兼容调用"和"HTTP 租户请求"在入口显式分开：内部后台若确需全局视图，
     走专用命名方法（如 `ReserveSystemResources` / `NodesForSystem`）或显式 `SystemContext`，
     不允许用 `tenantID == 0` 复用公共 API 并静默降级。
  2. 公共 store 方法统一 `if tenantID == 0 { return ErrTenantContextRequired }`；
     单测 fixture 显式构造租户，不再依赖 0 值兜底。
  3. 建议把 147 处判断按「正确拒绝 / 静默放行 / 需确认」拉一张清单逐项销账。

---

## 3. P1 — 应修

### P1-1 配额预留事务的并发边界

- **位置**：`internal/server/store/quota.go:122-190` `reserveTenantResourcesTxState`
- **现状**：先无锁查 active reservations（`:125`），再按 `(tenant_id, dimension)` 对
  `TenantQuotaUsage` 加 `clause.Locking{Strength: "UPDATE"}`（`:148`）；若 `usage` 行不存在，
  `First` 返回 `ErrRecordNotFound` 后直接 `Create`（`:150-154`）。
- **风险**：
  - `usage` 行首次并发创建依赖 SQLite 单 writer 串行化，缺少显式 upsert 保护；
  - `active` 读发生在锁之前，跨维度总配额（若有）没有统一锁；
  - 预留递增用 `CASE WHEN field + ? < 0 THEN 0`，释放用 `CASE WHEN field >= ? THEN field - ? ELSE 0`，
    两条路径的夹钳策略不完全对称，需确认不会掩盖超扣。
- **建议**：核对 `(tenant_id, dimension)` 唯一索引并把首次创建改为 upsert；明确是否存在
  跨维度汇总配额及对应锁粒度；补并发双租户同维度预留的 `-race` 用例。

### P1-2 生产迁移为测试夹具留豁免

- **位置**：`internal/server/store/migration_resource_grants.go`
  ```go
  if !db.Migrator().HasTable(&Tenant{}) || !db.Migrator().HasTable(&Storage{}) {
      return nil
  }
  ```
  注释写明是"历史迁移夹具只有 grant 表"的兼容。
- **风险**：生产 schema 迁移因测试夹具放宽前置条件，可能掩盖不完整初始化；
  与 `checkTenantDatabase` 的严格立场不一致。
- **建议**：在测试侧构造完整前置表，生产迁移遇到缺表直接失败。

### P1-3 平台 selection session 可列出全部租户的可见性确认

- **位置**：`internal/server/api/auth_tenant.go:20-40` `managementTenantSelected` 白名单允许
  `TenantID == 0` 的 selection session 访问 `GET /api/v1/platform/tenants` 等；
  `:249` `listPlatformTenants` 经 `requirePlatformAuditContext` 仅校验 `p.Role == "admin"` +
  访问原因 + correlation ID，随后 `Store.ListTenants()` 返回全部租户 DTO。
- **判断**：设计上是收紧的（平台管理员门禁 + 显式原因 + `platform.*` 审计），
  但需要产品确认"尚未选择租户的会话即可枚举所有租户"是否符合预期；
  同时确认 `reason` / `details`（`:393-430`）不落敏感信息。

---

## 4. P2 — 工程化与门禁

1. **大文件拆分建议独立成 commit**：`api/api.go -588`、`store/deploy.go -955`（+49），
   配合新文件 `api/router.go 605`、`store/instances.go 553`、`store/models.go 339`。
   这类重排会稀释 diff 审查质量，建议用 `git diff -M -C` 或符号级比对确认纯移动，
   提交时把重排与租户逻辑变更分开。
2. **架构预算与门禁阻塞不能放宽掩盖**：当前已知 `ui_antd_import_files 287/286`、
   `store DB accessor`、`api fanout`、超长文件超限；`TestSchedulingActivityAtFleetScale`
   p95 209–396µs 超 200µs 预算；L3 cgroup 权限失败且 root 重跑未出可采信证据；
   浏览器 E2E 与双租户负例矩阵、阶段 8 未执行。请按 ADR 0103 口径保持"实施中"。
3. **`scripts/check_source_hygiene.sh` 误伤面**：脚本拒绝所有 `._*` 文件以拦截 macOS
   AppleDouble，建议确认不会误伤合法文件名，并把 `COPYFILE_DISABLE=1` 写进归档命令从源头避免。
4. **UI 上下文切换验收**：`/tenant` 管理页、`TenantSwitcher`、`tenantContext`、i18n 已就位，
   但切换后缓存清理、资源刷新、权限态与跨租户浏览器负例尚无证据，
   是阶段 8 之前最需要优先补的一层。
5. **ADR 0103 维护形态**：单源归档本身符合规范，但本轮新增 538 行且大量是实施进度清单，
   容易让设计决策被进度日志淹没。建议后续把"进度快照"压缩成指向验收报告的小节，
   保持决策正文稳定。

---

## 5. 已确认做得好的部分（不要动）

- `checkTenantDatabase` 对旧单租户库的拒绝策略清晰，错误信息直接给出重装引导；
  `migrateDB` 对空库单事务初始化，中断后不留半成品。
- `managementTenantSelected` 在鉴权之前统一拦截未选租户的会话，覆盖不走业务中间件的路由。
- 平台管理员跨租户接口要求显式 `X-Aiseed-Access-Reason` / `X-Correlation-ID`、
  `target_tenant_id` 且写独立 `platform.*` 审计，不默认返回全平台事件。
- 大量 store 方法已规范使用 `ErrTenantContextRequired`；日志/SSE/terminal 长连接
  有运行期复核与撤权断开，方向正确。
- 配额预留/晋级/释放已有 `ReserveTenantResourcesPending`、`PromoteTenantReservations`、
  `ReleaseTenantReservations` 完整骨架，扩缩容、Benchmark 生命周期与 ZStack GPU lease
  已按租户闭环。

---

## 6. 修复原则与建议顺序

**原则**

1. **禁止把 `tenantID == 0` 当"跳过隔离"开关**：缺上下文一律报错，内部全局需求走显式命名入口。
2. **租户校验下沉到 service / store**：不能只在 API 层用 `ForRequest` 族函数挡一道。
3. **生产代码不为测试夹具放宽条件**。
4. **先写双租户负例再改代码**：此时应 RED，确认能复现缺口。

**顺序**

1. P0-1：补 batch 显式 ID 的双租户负例 → 改 `CheckLifecycle` / `Lifecycle` / `resource_batch.go`。
2. P0-2：拉 147 处清单分类销账 → 公共 API 对 0 报错 → 内部调用改显式入口。
3. P1-1 / P1-2：配额唯一索引与 upsert、迁移前置条件收紧。
4. P1-3：与产品确认 selection session 的平台目录可见性。
5. P2-1：确认纯重排并独立提交；P2-2：清架构预算、跑完整门禁；P2-4：补 UI 与双租户负例。
6. 阶段 8 双租户端到端验收，全部通过后才能改 ADR 0103 状态。

**定向验证命令（修复后）**

```bash
go test -race ./internal/server/deployment/... ./internal/server/api/... \
        ./internal/server/store/... ./internal/server/proxy/...
go build ./internal/... ./cmd/...
./scripts/check_architecture.sh
```

---

## 7. 边界与提醒

- 本评审**未执行任何测试或构建**，所有判断来自当前工作区 diff 与源码阅读；
  行号对应 HEAD `0e3054c` 的工作树，改动后以函数名定位。
- ADR 0103 明确首期是**空数据目录全新安装**，不支持旧单租户库原地升级、历史资源归属回填
  或旧凭证兼容；不要把"旧库防护"当成"可平滑升级"。
- 定向测试通过不等于首期交付；完整 `make test`、L2、L3、浏览器与双租户负例均未形成
  当前 SHA 的可采信通过证据，勿在汇报中标记为完成。
