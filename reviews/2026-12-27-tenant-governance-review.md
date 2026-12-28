# 2026-12-27 未提交代码评审与修改意见（ADR-0103 租户身份与资源治理）

- **评审对象**：`<repo>` 本地工作区未提交变更（当前会话目录 `<workspace>` 仅含 `reviews/`，非 git 仓库）
- **评审约束**：未拉取任何远程代码，未修改任何源码；仅基于本地 diff、只读静态检查与定向测试
- **变更规模**：1347 个文件（1175 M / 4 D / 168 未跟踪新增），+16636 / -7470 行；基线提交 `0e3054c docs: finalize multi-tenant ADR design`
- **主题**：ADR-0103 首期实施——身份/Principal、store tenant scope、grant/配额/审计、API/UI 租户切换、后台任务与观测隔离

---

## §1 结论摘要与门禁状态

**总体判断**：主体隔离架构方向正确（Principal 为权威租户来源、会话与 membership version 强绑定、平台 capability 五分钟有效期、审计哈希链、租金额额串行化），但**当前工作区不可提交**：核心包存在约 20 个测试失败；另有一处高优先级的授权语义不一致和若干权限口径/环境适配缺口。

| 检查项 | 结果 | 说明 |
| --- | --- | --- |
| `git diff --check` | PASS | 无空白/冲突标记 |
| `go build ./...` | PASS | 全仓编译通过（go1.26.11 darwin/arm64） |
| `go vet ./...` | PASS | 全仓静态检查通过 |
| `go test ./internal/server/auth` | PASS | 0.279s |
| `go test ./internal/server/proxy` | PASS | 28.4s |
| `go test ./internal/server/planning` | PASS | 6.0s |
| `go test ./internal/server/api` | **FAIL** | 1 个契约测试（3 个子用例） |
| `go test ./internal/server/store` | **FAIL** | 19 个用例，分 3 类根因 |
| 未跟踪文件卫生 | **FAIL** | 残留 rapid 失败回放，且 `.gitignore` 未覆盖 |

**建议提交顺序**：P0 全绿 → P1 安全边界收口 → 分阶段拆分提交 → 完整门禁。

---

## §2 P0 阻塞项与修改意见

### §2.1 核心包测试失败（阻塞 `make test`）

#### A. API 描述符契约未同步

- **失败用例**：`TestTenantManagementDescriptorUsesActualMembershipRole`（`tenant_viewer` / `tenant_operator` / `tenant_admin` 三个子用例）
- **位置**：`internal/server/api/tenant_management_descriptor_test.go:26-29` vs `internal/server/api/auth_tenant.go:544-558`
- **根因**：实现新增了 `accept_invitations` 与 `manage_invitations` 两个布尔字段，测试用 `reflect.DeepEqual` 比对完整 map，期望 map 未包含这两个键。

```go
// 建议：tenant_management_descriptor_test.go:25-28
admin := role == auth.TenantRoleAdmin
want := map[string]any{
    "tenant_id": float64(1), "members": admin, "create_local_accounts": admin,
    "manage_invitations": admin, "accept_invitations": true, // 新增字段
    "quotas": admin, "grants": admin, "audit": true, "platform": false,
    "roles": []any{"tenant_viewer", "tenant_operator", "tenant_admin"},
    "member_statuses": []any{"active", "suspended", "locked"},
    "platform_statuses": []any{"active", "suspended"},
}
```

补充要求：`accept_invitations` 为 `true` 的条件是 `id.session != nil`（与实现一致），`manage_invitations` 应为 `admin && id.session != nil`；可在同一测试里增加"平台 token 身份下两者均为 false"的负例。

#### B. 新增迁移 283/284 缺少 `users` 表存在性保护

- **失败用例**（8 个历史迁移/快照测试）：`TestImageIDVerificationColumnsAreDropped`、`TestRemainingMigrationsPreserveLegacyNodeGPUAndTopologyFields`、`TestBenchmarkCleanupReconcilesOccupiedMigrationVersions`、`TestOutOfBandRecoveryMigratesWhenVersion50IsOccupied`、`TestAnUpgradedCardTableLosesTheStoredVerdict`、`TestStoreTypedColumnsFreshAndUpgradedSchemasConverge` 等
- **报错**：`migration 283 (tenant_local_accounts): SQL logic error: no such table: users (1)`
- **根因**：`migrateTenantLocalAccounts`（`tenant_local_accounts.go:20-36`）与 `migrateLocalAccountLoginStatus`（`tenant_local_account_status.go:49-54`）用 `m.HasColumn(&User{}, ...)` / `AddColumn(&User{}, ...)` 直接操作 `users` 表；而旧 schema 重放夹具从 `users` 表创建之前的版本开始跑全量迁移链。其它历史迁移（如 `migrations.go:1443` 的 `dropInstanceInjectedArgs`）均以 `HasTable` 守卫。

```go
// 建议：tenant_local_accounts.go:20 与 tenant_local_account_status.go:49 开头统一加守卫
func migrateTenantLocalAccounts(db *gorm.DB) error {
    m := db.Migrator()
    if !m.HasTable(&User{}) {
        return nil
    }
    // 以下保持原逻辑
}

func migrateLocalAccountLoginStatus(db *gorm.DB) error {
    m := db.Migrator()
    if !m.HasTable(&User{}) || m.HasColumn(&User{}, "LoginStatus") {
        return nil
    }
    return m.AddColumn(&User{}, "LoginStatus")
}
```

> 注意：这与 ADR-0103 "不支持旧单租户库原地升级" 不冲突——此处保护的是仓库自身的全量迁移链测试夹具，不是为旧库开兼容窗口。

#### C. 旧测试夹具缺少有效租户 membership

- **失败用例**（API key 8 个，报 `not found`）：
  `TestResolveAPIKeyNamesTheKeyAndOwnerOnBothPaths` (`apikey_cache_test.go:320`)、`TestResolveAPIKeyConcurrentWaitersShareTheIdentity` (:350)、`TestAPIKeyExpiryHotCacheAndInternalScope` (`apikey_expiry_test.go:96`)、`TestAPIKeyRenewalPreservesOriginalCredentialAndBinding` (`apikey_renewal_test.go:21`)、`TestAPIKeyRenewalSerializesWithRenewalAndRevocation` (:65)、`TestScopedAPIKeyResolvesItsDeploymentsOnBothPaths` (`apikey_scope_test.go:109`)、`TestSetAPIKeyScopeForTenantRejectsForeignDeployments` (:209)、`TestAPIKeySuspensionPausesOnlyNewAuthentication` (`apikey_suspension_test.go:97`)
- **失败用例**（platform token 3 个，报 `tenant membership required`）：
  `TestPlatformTokenRenewalSerializesAndRollsBack` (`platform_tokens_test.go:222`)、`TestPlatformTokenRevokeRacingAVerifyIsNotCached` (:280)、`TestPlatformTokenRevokePublishesOnlyOnSuccess` (:356)
- **根因**：`CreateAPIKey` (`auth.go:173-179`) 与 `CreatePlatformToken` (`platform_tokens.go:127-151`) 现在都必须解析出唯一有效 membership；`listTenantMemberships` (`tenant.go:89-99`) 内连接 `users` 并要求 `u.login_status = LocalAccountActive`。旧夹具只创建了 membership 行或裸 `User{ID: 1}`，没有 `login_status = active` 的真实 `users` 记录，导致成员列表为空。
- **修改意见（两选一，推荐方案 1）**：
  1. 更新夹具：在 `openAPIKeyStore` / `newTestStore`  helper 中创建真实 `User` 行（`login_status = active`）并调用 `EnsureDefaultMembership`；随后 `CreateAPIKey` / `CreatePlatformToken` 的无 tenant 便利形式可用。
  2. 若测试目标是纯 credential 行为而非身份解析，改用租户显式变体 `CreateAPIKeyForTenant` (`auth.go:183`) / `CreatePlatformTokenForTenant` (`platform_tokens.go:155`)，但仍需提供满足 `tenantMembershipInDB` 的 `users` + `tenant_memberships` 行。
- **禁止做法**：不要为了通过测试在 `CreateAPIKey`/`CreatePlatformToken` 里回退"无 membership 时补默认租户"，这直接违背 ADR-0103 的拒绝猜测归属原则。

### §2.2 Grant action 包含语义不统一（安全/正确性）

`resource_grants.go:51-66` 的 `grantAllowsAction` 实现了派生包含（`manage ⊇ use ⊇ read`），但同一代码库中并存精确匹配 `grantHasAction`。完整对照见附录 B。

```text
租户管理员 PUT /tenant/grants {actions:["manage"]}
        │
        ├─ NarrowActions (:76)              → [read, use, manage]   （派生包含）
        ├─ narrow 校验 (:292)                → 允许收窄到 use / read （派生包含）
        ├─ resourceIDsForTenantAction (:50) → manage 算有 use/read   （派生包含）
        ├─ filterTenantCards (:132)          → manage 算有 use/read   （派生包含）
        ├─ ai_scope.go:127                   → manage 算有 use/read   （派生包含）
        │
        ├─ TenantHasResourceAction (:433)    → manage ≠ read/use     （精确匹配！）
        ├─ nodeGrantContext → 上述方法       → 节点读/写被拒         （精确匹配！）
        ├─ tenantGPUQuery (ai_scope.go:103)  → 节点级无 read/use      （精确匹配！）
        └─ fleet_nodes.go:210                → 手写 Use || Manage    （仅 read 包含）
```

**后果**：
1. 持有 `action_manage` 节点 grant 的租户，在 `/api/v1/nodes/{uuid}` 读路径会被 `nodeGrantContext` 返回 404；而在 GPU card/AI 路径被认为拥有对应权限。
2. 租户管理员依据 `NarrowActions` 把 `manage` 收窄为 `use`，`narrow` 校验通过，但运行时 `TenantHasResourceAction(..., GrantActionUse)` 对结果返回 false，造成权限"凭空消失"。

**推荐决策**（需先确认产品语义，再统一实现）：

| 方案 | 语义 | 影响 | 适用条件 |
| --- | --- | --- | --- |
| **A（推荐）** | 全部统一为 `grantAllowsAction`：manage 隐含 use/read，use 隐含 read | 只需替换 `TenantHasResourceAction:433`、`tenantGPUQuery:103`、`fleet_nodes.go:210` 为 `grantAllowsAction`；与 `NarrowActions`、narrow 校验、UI 展示一致 | 若 "manage 是强授权" 符合 ADR 中"更强 grant 包含基础动作"的既有注释（`resource_grants.go:55-57`） |
| B | 全部统一为 `grantHasAction`：动作完全正交 | 需同时收紧 `NarrowActions`、narrow 校验、`resourceIDsForTenantActionInDB`、`filterTenantCards`、`ai_scope.go:127`，并要求签发 grant 时显式列全所有动作 | 若要求最小权限严格不隐含 |

**落地建议（选 A）**：

```go
// resource_grants.go:433
return grantAllowsAction(row.Actions, action), nil

// ai_scope.go:103
if ... && grantAllowsAction(grant.Actions, action) {
    nodes = append(nodes, grant.ResourceID)
}

// fleet_nodes.go:210
if grantAllowsAction(grant.Actions, GrantActionRead) { ... }
```

并新增一张跨路径矩阵测试：对 `{read}`, `{use}`, `{manage}`, `{terminal}`, `{read,use,manage,terminal}` 五类 grant，分别断言 `TenantHasResourceAction`、`tenantGPUQuery`、`filterTenantCards`、`resourceIDsForTenantActionInDB`、`NarrowActions`、narrow 收窄是否一致；同时补"manage 收窄为 use 后仍能 use"的回归用例。

---

## §3 P1 安全边界与环境适配

### §3.1 权限模型双轨：账号级 admin 仍可绕过租户角色与 grant

`managementAdmin`（`internal/server/api/auth.go:389-407`）只校验 `id.claims.Role == "admin"`（账号级角色），不检查 `TenantRole`，也不要求平台 capability / 访问原因 / 审计。以下路由仍仅依赖它，其中标注「租户数据」的与 ADR-0103 的"平台管理员跨租户访问使用独立平台能力、专用接口、访问原因和审计"存在偏差：

| 路由 | 位置 | 资源类别 | 建议 |
| --- | --- | --- | --- |
| `DELETE /models/{id}/storages/{storage_id}` | `router.go:192` | 租户数据 | 改 `a.tenantRole(auth.TenantRoleOperator)` + store 侧按 Principal.TenantID 校验 Model |
| `POST /deployments/{id}/catalog-template` | `router.go:292` | 租户数据 | 改 `a.tenantRole(auth.TenantRoleViewer)` + deployment 归属校验 |
| `GET /nodes/{uuid}/terminal`（host target） | `terminal.go:120` | 平台事实 + 高危操作 | 保留 admin，但要求显式平台 capability 与审计，或至少记录平台审计事件 |
| `POST/PUT/DELETE /priority-classes` | `router.go:355-358` | 平台配置 | 保留 admin，无租户数据，可接受 |
| `POST /images/import`、`/images/sync` 等 | `router.go:210-215` | 平台事实 | 保留 admin，可接受 |
| `nodeAdminOnlyPath` 匹配的节点管理路由 | `nodes_list.go:424-427,459-473` | 平台事实，但影响租户实例（evict/restart/upgrade/ssh 写） | 保留 admin 的同时补平台审计与访问原因；若租户可触发，需评估撤权/drain 语义 |

**审计动作**：按 ADR-0103 的"三类资源归属"逐条给 `router.go` 加一列注释（平台事实 / 租户独占 / 显式共享），对「租户独占」逐条核对是否使用 `tenantRole`；对 `managementAdmin` 保留的高危平台操作统一走 `appendPlatformAudit`，避免无痕变更。

### §3.2 `nodeGrantContext` 基于字符串切分 URL.Path 判权

`internal/server/api/nodes_list.go:413-457` 从 `r.URL.Path` 手工切出 `parts[1]` 当节点 UUID，并自行推断 action；`NodeByUUID` 失败时直接 `next.ServeHTTP` 放行到 handler。

**风险**：URL 编码（%2F / %2E）、尾斜杠、路径形态与 chi 路由解析的差异，可能导致校验的节点与实际命中的路由参数不是同一个对象；未知 UUID 直接放过也削弱了"校验前置"的保证。

**修改意见**：

```go
func (a *apiHandlers) nodeGrantContext(next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        // 仅对实际声明了 {uuid} 的节点路由生效，用 chi 的路由参数
        uuid := strings.TrimSpace(chi.URLParam(r, "uuid"))
        if uuid == "" || resolveRequestPattern(r) == "" {
            next.ServeHTTP(w, r)
            return
        }
        tenantID := requestTenantID(r.Context())
        if tenantID == 0 {
            writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "tenant context required", nil)
            return
        }
        action := store.GrantActionRead
        if strings.HasSuffix(r.URL.Path, "/terminal") {
            action = store.GrantActionTerminal
        } else if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
            action = store.GrantActionManage
        }
        node, err := a.d.Store.NodeByUUID(uuid)
        if err != nil {
            writeErr(w, http.StatusNotFound, store.ErrNotFound) // 不再放行
            return
        }
        if nodeAdminOnlyPath(r.Method, ...) && a.requireManagementAdmin(w, r) {
            // 平台管理路径，补平台审计后放行
            next.ServeHTTP(w, r)
            return
        }
        ok, err := a.d.Store.TenantHasResourceAction(tenantID, store.ResourceTypeNode, node.ID, action, time.Now().UTC())
        // ... 保持原拒绝逻辑
    })
}
```

> 需与 §2.2 的 `grantAllowsAction` 统一结论联动；`nodeAdminOnlyPath` 的判定建议也改为基于 `resolveRequestPattern(r)` 与 `r.Method`，而非裸 `parts[2:]`。

### §3.3 HTTP + 纯 IP 环境下 `crypto.randomUUID()` 失效

- **位置**：`ui/src/session.ts:71-78` `notifyTenantChanged`；依赖方 `ui/src/events/changeStream.ts:51`、`ui/src/assistant/AssistantContext.tsx:289`
- **根因**：`crypto.randomUUID()` 仅在 Secure Context（HTTPS 或 localhost）可用。部署环境为纯 IP + HTTP，调用抛 `TypeError`，被同一 `try` 块吞掉，导致 `localStorage["aiseed.tenant"]` 不更新、跨标签 `storage` 事件不触发。SharedWorker SSE channel 名称包含 `lastTenantChange()`，旧 tenant generation 可能被复用。
- **修改意见**：

```ts
// ui/src/session.ts
function newTenantNonce(): string {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") {
    return crypto.randomUUID();
  }
  // HTTP + IP 非安全上下文回退：时间戳 + Math.random，只需保证跨标签唯一性，非安全凭据
  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}-${Math.random().toString(36).slice(2)}`;
}

export function notifyTenantChanged(tenantID: number) {
  try {
    window.localStorage.setItem(
      tenantStorageKey,
      JSON.stringify({ tenantID, nonce: newTenantNonce() }),
    );
  } catch {
    // 明确记录降级，避免静默失效
    console.warn("tenant generation unavailable; cross-tab transport cleanup degraded");
  }
  for (const listener of [...tenantListeners]) listener(false);
}
```

补充建议：更稳妥的做法是由 `/api/v1/auth/tenant/switch` 响应返回服务端生成的 `session_generation`，前端持久化该值，彻底摆脱对浏览器加密 API 的依赖。

### §3.4 rapid 失败回放残留与 `.gitignore` 规则失效

- **位置**：`.gitignore:76` `testdata/rapid/`；未跟踪文件 `internal/server/deployment/testdata/rapid/TestSelectedModelIsNeverSubstituted/TestSelectedModelIsNeverSubstituted-20261224182155-57590.fail`
- **根因**：gitignore 模式含中间斜杠，按相对根目录匹配，只忽略 `<root>/testdata/rapid/`，未覆盖嵌套的 `internal/server/deployment/testdata/rapid/`。`git check-ignore -v --no-index` 可复现（根路径命中、嵌套路径不命中）。
- **失败内容**：`the target reads the selected copy, yet evaluate forecasts a download from huggingface` —— 这是 `TestSelectedModelIsNeverSubstituted` 的真实属性测试反例（目标读取选中的副本，但 evaluate 预测从 huggingface 下载），与本次模型来源租户化改动高度相关。
- **修改意见**：
  1. `.gitignore:76` 改为 `**/testdata/rapid/`。
  2. 在提交前用该回放文件复现并确认是否已修复：`go test ./internal/server/deployment -run TestSelectedModelIsNeverSubstituted -rapid.checks=1000 -v`（注意 rapid 可能改写/删除回放文件，复现前先备份到 `/tmp`）。
  3. 若缺陷仍在，优先修复模型来源选择/评估不一致，不要让失败回放随工作区漂移。

---

## §4 P2 质量与交付完整性

1. **重复 membership 查询**：`internal/server/api/auth.go:202-218` 的 `authenticateManagement` 对 `session.ActiveTenantID != 0` 连续两次调用 `TenantMembershipForUser`（一次校验 version，一次取 Role）。复用第一次结果，每请求少一次 DB 往返。
2. **Principal 契约不完整**：`auth.go:306` 构造 `auth.Principal` 时未填 `RequestID`（ADR-0103 阶段 1 契约要求 Principal 携带 request/correlation ID），`Capabilities` 仅在 `platformCapability` 中间件填充。建议统一在 `managementAuth` 填充 `RequestID = middleware.GetReqID(r.Context())`。
3. **平台审计证据可自填**：`auth_tenant.go:300-367` 的 `reason` 与 `correlation_id` 完全由调用方请求头/查询参数提供，存在伪造或复用风险；虽符合 ADR "显式提交" 要求，但建议对 `reason` 做换行控制字符过滤（审计日志注入）并限制 `X-Correlation-ID` 字符集。另 `target != 0` 的存在性校验调用 `ListTenants()` 全表读入内存逐条比对（:348-365），可改为单条 `TenantByID` 查询。
4. **审计细节静默丢弃**：`storeAuditDetails` (`auth_tenant.go:397-406`) 在 `json.Marshal` 失败时返回空串，会无声丢失审计上下文；建议返回错误或记录告警。
5. **ADR 文档元数据不一致**：`docs/adr/0103` frontmatter `updated: 2026-12-27`，正文首行仍是 `（2026-12-25 更新）`；状态为"实施中（首期尚未完成验收）"，与 1347 文件一次性提交的产品承诺需谨慎对齐。
6. **单批变更过大，建议按阶段拆分提交**（每阶段保持 `make test` 绿）：
   - C1：身份根、Tenant/Membership/ManagementSession、Principal、登录/切换（266 + 283/284/285 迁移）
   - C2：store tenant scope、grant/quota/audit（267–282 迁移）
   - C3：API 路由授权矩阵、平台 capability、UI 租户切换与状态清理
   - C4：后台任务/controller/proxy/观测与 SSE/terminal 撤权
   - 删除的 4 个文件（`api.go`、`models_presence_read.go`、`provider_delete.go`、`proxy/input_modalities_cache.go`）与新增 `router.go`/`router_public.go` 属于重组，建议在 C3 的 commit message 中给出映射说明。
7. **既有已知门禁失败不可掩盖**：ADR-0103 记录的云主机 API suite `TestSchedulingActivityAtFleetScale` 性能预算失败、UI antd 预算 `287/286` 属于既有问题，不要通过放宽预算使其变绿；在提交说明中如实标注。

---

## §5 验证清单（建议执行顺序）

```bash
cd <repo>

# 1. P0 修复后：核心包与整仓单测
go test -count=1 ./internal/server/auth ./internal/server/api ./internal/server/store
make test

# 2. 并发与撤权重点包（-race；CLAUDE.md 记录大包需 -timeout 40m）
go test -race -timeout 40m -count=1 ./internal/server/store ./internal/server/api ./internal/server/controller

# 3. 授权语义统一后的跨路径矩阵与负例
go test -count=1 -run 'TenantGrant|GrantScope|TenantHasResourceAction|TenantManagementDescriptor' ./internal/server/store ./internal/server/api

# 4. rapid 失败回放复现（先备份到 /tmp，避免被 rapid 改写）
cp internal/server/deployment/testdata/rapid/TestSelectedModelIsNeverSubstituted/*.fail /tmp/
go test ./internal/server/deployment -run TestSelectedModelIsNeverSubstituted -rapid.checks=1000 -v

# 5. 静态与卫生门禁
go vet ./...
git diff --check
./scripts/check_source_hygiene.sh
git status --short   # 确认无 .fail 回放等残留未跟踪文件
```

完整验收仍需按 `make test` → 相关 `-race`/`vet` → L2/L3 → 浏览器 E2E → 规模用例执行，并保留每层证据；`test-l3` 需确认真实执行数与跳过数，避免依赖缺失造成的"假绿"。

---

## 附录 A：失败用例清单（按根因归类）

| 类别 | 数量 | 典型报错 | 代表用例 |
| --- | --- | --- | --- |
| API 描述符契约 | 1（3 子用例） | `descriptor=map[...] want=map[...]` 差 `accept_invitations`/`manage_invitations` | `TestTenantManagementDescriptorUsesActualMembershipRole` |
| 迁移链缺表守卫 | 8 | `migration 283 (tenant_local_accounts): no such table: users` | `TestRemainingMigrationsPreserveLegacyNodeGPUAndTopologyFields` 等 |
| API key 夹具缺 membership | 8 | `not found` | `TestResolveAPIKeyNamesTheKeyAndOwnerOnBothPaths` 等 |
| Platform token 夹具缺 membership | 3 | `tenant membership required` | `TestPlatformTokenRenewalSerializesAndRollsBack` 等 |

## 附录 B：Grant action 判定规则跨路径对照

| 调用点 | 文件:行 | 判定函数 | 语义 |
| --- | --- | --- | --- |
| `NarrowActions` | `store/resource_grants.go:76` | `grantAllowsAction` | 派生包含 |
| `filterTenantCards` | `store/resource_grants.go:132` | `grantAllowsAction` | 派生包含 |
| `grantTenantResource` narrow 校验 | `store/resource_grants.go:292` | `grantAllowsAction` | 派生包含 |
| `TenantHasResourceAction` | `store/resource_grants.go:433` | `grantHasAction` | **精确匹配** |
| `resourceIDsForTenantActionInDB` | `store/resource_grant_scope.go:50` | `grantAllowsAction` | 派生包含 |
| `tenantGPUQuery`（节点级） | `store/ai_scope.go:103` | `grantHasAction` | **精确匹配** |
| `tenantGPUQuery`（GPU 子范围） | `store/ai_scope.go:127` | `grantAllowsAction` | 派生包含 |
| `fleet_nodes.go` 投影 | `store/fleet_nodes.go:210` | 手写 `Use \|\| Manage` | 部分包含 |

> 目标：全表收敛到单一函数（推荐 `grantAllowsAction`），并由 §2.2 的跨路径矩阵测试锁定。
