# ADR-0103 租户治理 · 84 小时开发与测试执行手册（Runbook）

- **执行对象**：`<repo>` 本地工作区未提交变更（ADR-0103 首期实施，2026-12-27 版本：1421 项改动，+18126/-7916，179 新增）
- **基线提交**：`0e3054c docs: finalize multi-tenant ADR design`
- **配套评审**：`reviews/2026-12-27-tenant-governance-review.md`（问题定位与补丁细节以该文档为准）
- **假定节奏**：24 小时连续推进，代码线与测试/门禁线并行；总窗口 **84 小时**，4 个检查点（24 / 50 / 70 / 84h）
- **文档用途**：照着做。每步给出动作 → 必跑命令 → 退出条件 → 提交内容；不满足退出条件不进入下一步。

---

## §0 执行前准备（S0 前半段，约 30 分钟）

### 0.1 路径与约定

```bash
export REPO=<repo>     # 代码仓库
export GATE=/tmp/aiseed-gate                 # 独立门禁工作树（全量测试跑在这里）
export LOGS=/tmp/aiseed-runbook-logs         # 所有测试日志统一落这里
mkdir -p "$LOGS"
```

**两条纪律先写死**：

1. **不拉远程**。全程基于本地工作区；`check_architecture.sh` 的基线对比（与 origin/master merge-base）在无基线时只打印 NOTE 不失败，不因此去 fetch。
2. **门禁不可放宽**。`scripts/arch-constraints.txt` 的 `max` 键只降不升；确需放宽必须在 `scripts/arch-constraints.md` 写 `- 放宽` 行并挂 Jira 工单，本排期不允许作为默认选项。

### 0.2 基线快照（先做，动作要快）

```bash
cd "$REPO"
git status --short                                  > /tmp/aiseed-baseline-status.txt
git diff                                            > /tmp/aiseed-baseline.patch
git ls-files --others --exclude-standard            > /tmp/aiseed-baseline-untracked.txt
tar czf /tmp/aiseed-baseline-untracked.tgz $(git ls-files --others --exclude-standard) 2>/dev/null || true
git log -1 --oneline
```

记录已知红项（S0 结束前必须确认现状未变）：

| 已知红项 | 位置 | 现象 |
| --- | --- | --- |
| `TestReadsThatActAndReadsThatReachOutside` | `internal/server/api/platform_limit_test.go:141` | 实现 21 条，表 20 条：新增 `GET /api/v1/platform/nodes/{uuid}/host-terminal` 未入表 |
| `ui_copy_inline_help_refs` | `ui/src/components/agentUpgrades/UpgradeRunDrawer.tsx:74` | 96/95，超 1（新增 `batchUpgrade.stopHelp` 内联帮助引用） |
| **P0 安全** `tenantRole` 未校验令牌作用域 | `internal/server/api/auth.go:348-363` | `PlatformTokenRead` 令牌 + `tenant_admin` membership 可写租户配额 |

### 0.3 环境预检（**第 0 小时必须并行启动**，不等代码）

```bash
go version                      # 期望 go1.26.11 左右
node --version && npm --version # UI 测试与 i18n 检查需要
python3 -c 'import playwright; print("playwright ok")'   # 浏览器 e2e 需要
docker info >/dev/null 2>&1 && echo "docker ok" || echo "docker MISSING"
```

| 环境项 | 用途 | 不可用时的处理 |
| --- | --- | --- |
| Go 工具链 | 全部 Go 测试 / 门禁 | 阻塞，先装 |
| Node + UI 依赖（`ui/node_modules`） | `test-ui` 四片、`i18n-check`、`make ui` | 阻塞 UI 线，`cd ui && npm ci` |
| Docker（Linux 主机更佳） | `make test-l3`、L2 部分用例 | L3 顺延，记录缺口，**不得**据此宣布阶段 8 通过 |
| Python Playwright + Chromium | 浏览器 e2e（`test/e2e/*_browser.py`、`ui/tests/browser/*.py`） | 同上，阶段 8 记阻塞 |
| Linux 机器（x86_64） | L3 cgroup 权限、200 节点性能用例 | 尽早在 24h 前拿到，否则总工期 +1～2 天 |

### 0.4 门禁工作树（每步提交后使用）

```bash
# 每次拿到提交 SHA 后（比如 C1）：
git -C "$REPO" worktree add --detach "$GATE" <sha>
# 首次需把 UI 构建产物带过去，否则 internal/server/webui 的 embed 编译不过：
cp -R "$REPO/internal/server/webui/dist" "$GATE/internal/server/webui/dist" 2>/dev/null || (cd "$GATE" && make ui)
# 之后每轮换提交：
git -C "$GATE" checkout --detach <new-sha>
# 收尾：
git -C "$REPO" worktree remove --force "$GATE"
```

说明：工作树与主工作树共享 `GOCACHE`，第二轮起增量编译很快；主工作树可继续改下一步代码，互不干扰。

---

## §1 测试分层速查（L0–L3）

| 层 | 跑什么 | 命令 | 单次耗时 | 何时跑 |
| --- | --- | --- | --- | --- |
| **L0 定向** | 改动点相关用例，正则匹配 | `CGO_ENABLED=0 go test ./internal/server/auth ./internal/server/store ./internal/server/api -run 'Tenant\|Grant\|Quota\|Migration\|PlatformLimit\|PlatformToken\|ReadsThatAct'` | 10s–2min | 每次改完保存后 |
| **L1 受影响包** | 完整包 + 数据竞争 | `CGO_ENABLED=0 go test -race -timeout 40m ./internal/server/auth ./internal/server/store ./internal/server/api ./internal/server/proxy ./internal/server/planning` | 20–60min | 每步提交前，后台跑 |
| **L1.5 静态与契约** | 卫生、架构预算、API 约定、变更记录 | 见 §1.2 | 3–5min | 每次提交前 |
| **L2 全量** | 整个 `./...` 三片 + UI 四片 | 见 §1.1 | 40–60min（并行） | 只在 24 / 50 / 70 / 84h 检查点 |
| **L3 分层与验收** | L2/L3/kind、浏览器、阶段 8 | 见 §1.3 | 3 分钟～数小时 | 66h 后在 Linux 上做 |

### 1.1 全量 Go 三片 + UI 四片（与 CI 同口径）

```bash
# Go 包级三片，跑在门禁工作树
cd "$GATE"
for i in 1 2 3; do
  ( pkgs=$(CGO_ENABLED=0 ./scripts/go_package_shard.sh $i/3 ./...) \
    && CGO_ENABLED=0 go test -count=1 -timeout 30m $pkgs > "$LOGS/gate-go-shard-$i.log" 2>&1 ) &
done
wait
grep -E '^(FAIL|--- FAIL|ok\s)' "$LOGS"/gate-go-shard-*.log | grep -E 'FAIL' || echo "GO 3 SHARDS OK"

# UI 四片（CI 用 TEST_SHARD，npm test 内建 --test-shard）
cd "$GATE/ui"
for s in 1/4 2/4 3/4 4/4; do
  TEST_SHARD=$s npm test > "$LOGS/gate-ui-${s//\//-}.log" 2>&1 &
done
wait
grep -lE '^# fail [1-9]|failing' "$LOGS"/gate-ui-*.log || echo "UI 4 SHARDS OK"
```

> 说明：CI 中 `test` job 以 45 分钟超时为上限，`internal/server/api` 单包在 CI 可达 433–600s；拆三片后并行墙钟约 40–60 分钟。不要直接 `make test` 串行等待——`make test` 会先串行构建 UI 与整套静态门禁再跑全量 `go test ./...`，单次以小时计，只适合作为最终兜底或本地无并行条件时使用。

### 1.2 静态与契约门禁（提交前必跑）

```bash
cd "$REPO"   # 或门禁工作树（有改动时）
./scripts/check_source_hygiene.sh
./scripts/check_architecture.sh
CGO_ENABLED=0 go run ./scripts/apiconv
CGO_ENABLED=0 go run ./scripts/changerecord
go vet ./...
gofmt -l internal pkg cmd | head        # 期望无输出
make i18n-check                          # 改了前端文案/词条时必跑
```

要点：
- `changerecord` 规则在 `scripts/change-record-rules.txt`：contract 路径要求**同一个已提交 diff** 里带 `docs/` 或 `docs/adr/` 变更；decision 路径要求新增/更新带 `decision`/`rejected` frontmatter 的 ADR。没有 N/A 开关。**尽早 commit，不要等最后一步才检查。**
- `check_architecture.sh` 会跑 `check_ui_architecture.sh` 和一堆 ratchet；当前唯一的红线是 `ui_copy_inline_help_refs` 96/95，S1 修掉。
- 架构预算回归（vs baseline）只有在能解析 merge-base 时才对比；本地无 origin 时跳过，以 CI 结果为准。

### 1.3 Linux 上的 L2 / L3 / 浏览器（66h 之后）

```bash
# L2 多进程（3 片；test/l2/shard-weights.txt 会按实测时长均衡）
make test-l2 GO_TEST_FLAGS=-v L2_SHARD=1/3
make test-l2 GO_TEST_FLAGS=-v L2_SHARD=2/3
make test-l2 GO_TEST_FLAGS=-v L2_SHARD=3/3

# L3 容器级（需 docker daemon；严格模式 fail 而不是 skip）
AISEED_TEST_STRICT=1 make test-l3

# tagged 套件至少能编译（不进 untagged 的 ./...）
make check-tagged-build

# 浏览器/布局回归（按需）
make test-ui-motion
make test-ui-playground-layout
python3 ui/tests/browser/agent_upgrade_results_layout.py
```

### 1.4 测试编排纪律

1. **改码不污染门禁**：全量门禁跑在**已提交**的独立 worktree；主工作树改下一步代码。门禁开始前先 `git commit` 定版，收尾时归档日志路径。
2. **不原地反复重跑全量**：先 L0 定向判红刚改的逻辑，再提交、起后台 L2；下一步改码期间只等结果，不暂停等待。
3. **失败处置**：
   - 保存日志：`cp "$LOGS/..."` 留档，不要覆盖同一路径重跑；
   - 单例复现：`go test -count=1 -run '^TestName$' ./pkg`；`-count=1` 只用于复核，日常利用 Go 缓存加速；
   - 只允许三类修法：**修代码、补真实夹具/期望、补守卫**；不允许 skip、不允许放宽预算、不允许改 `-timeout` 掩盖。
4. **flaky 判定**：同一提交连续两次 `-count=1` 失败/成功不一致才记 flaky，记录到 §8 执行日志，不阻塞主线但要进 known issues。
5. **L0 不替代 L1**：`-run` 正则只是快筛，每步提交前仍必须跑受影响包全量（可后台）。

---

## §2 84 小时总排期

| 时段 | 步骤 | 主题 | 检查点 |
| --- | --- | --- | --- |
| 0–1h | S0 | 基线冻结 + 环境预检 | — |
| 1–5h | S1 | P0 止血：token scope、失败表、UI 预算 | — |
| 5–14h | S2 | 授权矩阵与残余 `managementAdmin` 路由收口 | — |
| 14–24h | S3 | 存储 scope 与迁移守卫 | **CP1 @24h** |
| 24–38h | S4 | 配额 reservation 闭环 | — |
| 38–50h | S5 | 后台任务与流式租户上下文 | **CP2 @50h** |
| 50–58h | S6 | 审计与可观测 | — |
| 58–70h | S7 | 前端租户态 + 浏览器 | **CP3 @70h** |
| 70–84h | S8 | 全量门禁 + L2/L3 + 阶段 8 验收 + ADR 收敛 | **CP4 @84h** |

每个检查点都在**门禁工作树**上跑全量三片 + UI 四片（单轮约 40–60 分钟），不通过则不得进入下一大段；修复后重跑。L0/L1 则每步随行。

---

## §3 逐步执行卡

### S0 基线冻结（0–1h）

- **动作**：执行 §0 全部命令；确认三条已知红项现状；把环境预检结果写进 §8 日志；若 Linux 机器/Playwright 不可用，立刻标记并给出最晚就绪时间。
- **必跑**：`git status --short | wc -l`、`go version`、`docker info`、`python3 -c 'import playwright'`、`node -v`。
- **退出条件**：
  - [ ] 基线快照文件已生成（4 个文件在 `/tmp/aiseed-*`）
  - [ ] 三条已知红项与评审一致或差异已记录
  - [ ] 环境可用性结论（哪些可用、哪些缺、何时补齐）
- **提交**：无。

---

### S1 P0 止血（1–5h）

- **改动**：
  1. `internal/server/api/auth.go:348-363` 的 `tenantRole`：在角色判定之前加令牌影响校验。参考 `requireTenantAdmin` / `requireManagementAdmin` 的写法引用 `tokenAllowsImpact(requestToken(r), r.Method, resolveRequestPattern(r))`，不通过直接 `403`。
  2. `internal/server/api/platform_limit_test.go:141`：期望表补 `{"GET /api/v1/platform/nodes/{uuid}/host-terminal", platformChange, "opens a host shell on a machine"}`，期望数量 20 → 21；同时把该路径补进 `aihelper.SensitiveTokenGET`（`internal/server/api/route_impact.go`，与 `/nodes/{uuid}/terminal` 对齐）。
  3. `ui/src/components/agentUpgrades/UpgradeRunDrawer.tsx:74`：去掉 `<p>{t("batchUpgrade.stopHelp")}</p>` 的内联帮助引用（改成普通说明句或移入对应 `Tooltip`/`Help` 入口），把 `ui_copy_inline_help_refs` 从 96 拉回 95，不改预算文件。
- **新增负例（本步就写）**：`PlatformTokenRead` 令牌 + 账号具备 `tenant_admin` membership 时，`PUT /api/v1/tenant/quotas`、`PUT /api/v1/tenant/grants`、`PATCH /api/v1/tenant/members/{user_id}` 必须 `403`；同一令牌的只读租户查询 `GET` 仍 `200`。
- **必跑**：
  ```bash
  CGO_ENABLED=0 go test ./internal/server/api -run 'TenantRole|ReadsThatAct|PlatformLimit|TenantManagement' -count=1 -v
  CGO_ENABLED=0 go test ./internal/server/api -run 'Tenant' -count=1
  ./scripts/check_architecture.sh
  go vet ./...
  ```
- **退出条件**：
  - [ ] 只读令牌写租户管理接口 403 负例通过
  - [ ] `TestReadsThatActAndReadsThatReachOutside` 通过（21/21）
  - [ ] `check_architecture.sh` 通过（inline help 96/95 消除）
  - [ ] `api` 包 `Tenant|Platform` 相关用例全绿
- **提交**：`fix(auth): enforce token impact in tenantRole middleware`（可合并为一个提交，附测试与文案修复）；若碰到 contract/decision 路径，按 §5 带 docs。

---

### S2 授权矩阵收口（5–14h）

- **动作**：
  1. 清点残余账号级门禁：`grep -nE 'managementAdmin|managementAuth|tenantRole|platformCapability' internal/server/api/router.go`，逐条归入「平台事实」或「租户数据」。
  2. 重点核对：`POST /api/v1/deployments/{id}/catalog-template`（`router.go:293` 仅 `managementAuth`，`tenant_viewer` 可带 `includeEnv` 导出环境变量 → 至少 `tenantRole(operator)` 并进 token impact）；`/images/{id}/nodes/{uuid}/sync|retry` 与相邻 `probe/cancel/remove/inspect`（`router.go:221-225`）口径是否一致；host terminal 走平台 capability 而非 `managementAdmin`。
  3. `nodeGrantContext`（`nodes_list.go`）与各处 `grantAllowsAction` 统一：确认只用一种判定，删掉残留 `grantHasAction` 精确匹配用法（若有）。
  4. capability 覆盖复核：`platform_node_operations.go`、`platform_agent_upgrades.go`、`platform_terminal.go` 与 ADR 阶段 4 的目标租户/原因/审计要求逐条对照。
- **新增负例**：按 §4 矩阵补表测（viewer/operator/admin × 路由 × read/write token；跨租户改 id 404/403；grant 收窄到 read 后写操作 403）。
- **必跑**：
  ```bash
  CGO_ENABLED=0 go test ./internal/server/api -run 'Tenant|Grant|Platform|Authorization|Terminal' -count=1
  CGO_ENABLED=0 go test -race -timeout 40m ./internal/server/api ./internal/server/auth > "$LOGS/s2-race.log" 2>&1 &
  ```
- **退出条件**：
  - [ ] 残余 `managementAdmin` 路由清单已闭环：每条要么迁移要么在评审文档里写明「平台事实」理由
  - [ ] 新负例全部通过；`api`、`auth` 包全绿且 `-race` 通过
  - [ ] `check_architecture.sh`、`apiconv` 通过
- **提交**：`fix(api): close tenant authorization gaps on remaining management routes`（按域可拆 2 个）。涉及 `docs/reference/api.md` 的同步更新。

---

### S3 存储 scope 与迁移（14–24h）

- **动作**：
  1. 核对 store 查询与缓存全链路 tenant scope：`internal/server/store/*`、`internal/server/api/storage_cache_status.go`（清理只剩测试调用的 `fillStorageCaches` 死代码）、SSE/WS 推送路径。
  2. 迁移守卫：确认新迁移（283/284 等）对 `users` 等前置表有 `HasTable` 保护；核对历史重放夹具（`seedHistoricalUsersTable`）覆盖。
  3. 跨租户 store 负例：按 tenant 过滤的列表/详情/删除，跨租户 id 返回 not found 且不泄漏存在性。
- **必跑**：
  ```bash
  CGO_ENABLED=0 go test -count=1 ./internal/server/store
  CGO_ENABLED=0 go test -count=1 -run 'Migration|Replay|Legacy' ./internal/server/store ./internal/server/api
  CGO_ENABLED=0 go test -count=1 ./internal/server/auth ./internal/server/api -run 'Tenant|Scope'
  ```
- **退出条件**：
  - [ ] `store` 全绿（含历史迁移重放/legacy 夹具）
  - [ ] 跨租户 store 负例通过
  - [ ] 提交 C3 已在门禁工作树就绪，可起全量三片
- **检查点 CP1 @24h**：见 §5。
- **提交**：`fix(store): scope tenant queries and guard legacy migration replay`。

---

### S4 配额 reservation 闭环（24–38h）

- **动作**：模型存储、批处理、ZStack GPU lease 之外的异步路径与后台任务补统一事务 reservation；重启恢复（未完成 reservation 的回收/重算）；并发超卖防护；故障注入测试（事务中断、重复提交、重启重启）。
- **必跑**：
  ```bash
  CGO_ENABLED=0 go test -count=1 ./internal/server/store -run 'Quota|Reservation'
  CGO_ENABLED=0 go test -count=1 ./internal/server/api -run 'Quota|Reservation|Batch|Benchmark|Storage'
  CGO_ENABLED=0 go test -race -timeout 40m ./internal/server/store ./internal/server/api -run 'Quota|Reservation'
  ```
- **退出条件**：
  - [ ] 配额/预留专项测试全绿（含并发与重启恢复）
  - [ ] 受影响包 `-race` 通过
- **提交**：`feat(quota): close async reservation paths for model storage and batch jobs`。

---

### S5 后台与流式租户上下文（38–50h）

- **动作**：逐条给后台消费方和长连接补租户上下文与越界拒绝：controller/循环任务、下载与复制重试队列、SSE 通道（`changeStream` 服务端）、WebSocket/终端、MCP 调用、AI 助手会话；检查后台查询是否 `s.db` 全局查询而非 tenant 作用域；撤权/切租户时关闭或重校验连接。
- **必跑**：
  ```bash
  CGO_ENABLED=0 go test -count=1 ./internal/server/api -run 'Stream|SSE|Terminal|WebSocket|MCP|Assistant|Tenant'
  CGO_ENABLED=0 go test -count=1 ./internal/server/... -run 'Tenant|Context' > "$LOGS/s5-tenant-context.log" 2>&1
  CGO_ENABLED=0 go test -race -timeout 40m ./internal/server/api ./internal/server/store > "$LOGS/s5-race.log" 2>&1 &
  ```
- **退出条件**：
  - [ ] 每个后台/流式消费方至少一条「跨租户/撤权即失」负例并全绿
  - [ ] `api` 包全量 `-race` 通过
- **提交**：`fix(server): enforce tenant context in background jobs and streams`。
- **检查点 CP2 @50h**：见 §5。

---

### S6 审计与可观测（50–58h）

- **动作**：审计导出、保留期与完整性检查运营化；`appendAuditEventTx` 与审计链锁约束复查（避免事务内重复拿锁/漏锁）；脱敏（平台 capability 证明、原因字段、导出内容）；低基数指标（禁止把 tenant id 当指标标签，租户维度放日志/审计而非 labels）；事件隔离（SSE payload 含租户过滤）。
- **必跑**：
  ```bash
  CGO_ENABLED=0 go test -count=1 ./internal/server/store -run 'Audit'
  CGO_ENABLED=0 go test -count=1 ./internal/server/api -run 'Audit|Metric|Export'
  ```
- **退出条件**：
  - [ ] 审计链并发/篡改检测测试通过
  - [ ] 导出/保留/完整性接口测试通过且按租户过滤
  - [ ] 指标无租户高基数标签（grep 检查）
- **提交**：`feat(audit): add tenant-scoped audit export, retention and integrity checks`。

---

### S7 前端租户态 + 浏览器（58–70h）

- **动作**：`TenantSwitcher`、`tenantContext.tsx`、`session.ts`、`changeStream.ts` 的切换清理链路（旧 tab 失效、SharedWorker/SSE 通道重建、缓存失效）；权限态 UI 与后端角色一致（tenant_viewer 不显示写按钮）；扩展 `test/e2e/tenant_switch_boundary.py`、`assistant_tenant_switch_browser.py` 覆盖双租户切换与旧请求 401/403。
- **必跑**：
  ```bash
  cd ui && for s in 1/4 2/4 3/4 4/4; do TEST_SHARD=$s npm test > "$LOGS/s7-ui-${s//\//-}.log" 2>&1 & done; wait
  make i18n-check
  AISEED_TEST_STRICT=1 python3 test/e2e/tenant_switch_boundary.py
  AISEED_TEST_STRICT=1 python3 test/e2e/assistant_tenant_switch_browser.py
  ```
- **退出条件**：
  - [ ] UI 四片全绿；`i18n-check` 通过
  - [ ] 浏览器租户切换脚本在真实 Chromium 通过（截图/账本归档）
  - [ ] `check_architecture.sh` 仍通过
- **提交**：`feat(ui): tighten tenant switch cleanup and permission states`。
- **检查点 CP3 @70h**：见 §5。

---

### S8 全量门禁 + 阶段 8 验收（70–84h）

- **动作**：
  1. 门禁工作树跑全量：Go 三片、UI 四片、受影响包 `-race`、`check-tagged-build`、`test-extapi`/`test-pluginsdk`。
  2. Linux 上跑 `make test-l2 L2_SHARD=1/3..3/3`、`AISEED_TEST_STRICT=1 make test-l3`、可行时 `make test-l3-kind`。
  3. 阶段 8 双租户矩阵逐格取证（§7），每格归档请求/响应、独立 DB 查询输出、日志与浏览器账本。
  4. 更新 `docs/adr/0103-tenant-identity-and-resource-governance.md` 状态/快照日期与验收阻塞说明；`docs/reference/api.md` 同步；ADR 若含决策变更需满足 changerecord frontmatter。
- **必跑**：§5 CP4 清单全部勾选；`CGO_ENABLED=0 go run ./scripts/changerecord` 在最终提交上通过。
- **退出条件**：
  - [ ] 所有门禁在**干净提交树**通过，日志归档在 `$LOGS`
  - [ ] 阶段 8 矩阵逐格有证据，无 SKIP 冒充通过（`AISEED_TEST_STRICT=1`）
  - [ ] ADR 状态与文档同步；CI 同级检查全部复现通过
- **提交**：`docs(adr-0103): record phase-8 dual-tenant acceptance evidence`。

---

## §4 每步必补的最少负例矩阵

参数化表测即可，避免堆砌重复用例：

| # | 场景 | 期望 |
| --- | --- | --- |
| 1 | `PlatformTokenRead` + 账号具备 `tenant_admin` membership，写租户管理接口（配额/授权/成员） | 403；只读查询 200 |
| 2 | `tenant_viewer` 写租户数据接口 | 403 |
| 3 | 跨租户 URL id / body `tenant_id` / SSE 通道 | 404 或 403，响应体不泄漏存在性 |
| 4 | grant 收窄到 `use`/`read` 后执行写/管理动作 | 拒绝；与 `grantAllowsAction` 语义一致 |
| 5 | 移除成员/撤销 grant 后下一条请求（含长连接） | 立即 401/403；SSE/WS 断开或重校验失败 |
| 6 | 切租户后旧会话/旧租户 cookie 重放 | 401 或被重定向到正确租户，不返回原租户数据 |
| 7 | 配额硬上限下并发创建/扩容 | 不超卖；reservation 事务一致；重启后不丢不重复 |

---

## §5 检查点门禁清单

命令均在门禁工作树（干净提交）执行，日志写入 `$LOGS/cpN-*.log`。

### CP1 @24h（S1–S3 完成）

- [ ] `go build ./...`、`go vet ./...` 通过
- [ ] `./scripts/check_source_hygiene.sh` 通过
- [ ] `./scripts/check_architecture.sh` 通过
- [ ] `CGO_ENABLED=0 go run ./scripts/apiconv` 通过
- [ ] `CGO_ENABLED=0 go run ./scripts/changerecord` 通过
- [ ] Go 三片全绿：`$LOGS/cp1-go-shard-{1,2,3}.log`
- [ ] UI 四片全绿：`$LOGS/cp1-ui-*.log`
- [ ] L1 `-race`（auth/api/store）通过
- [ ] 拒绝项 1–4 的负例通过

### CP2 @50h（S4–S5 完成）

- [ ] CP1 全部重跑通过
- [ ] 配额/预留专项 + 并发/重启恢复测试通过
- [ ] 后台与流式租户上下文负例（#5、#6）通过
- [ ] `api` 包 `-race` 通过
- [ ] 无新增 `TODO`/`FIXME` 留到验收（grep 新增 diff）

### CP3 @70h（S6–S7 完成，进入验收前）

- [ ] CP2 全部重跑通过
- [ ] 审计导出/保留/完整性测试通过；指标无高基数租户标签
- [ ] UI 四片、`i18n-check`、浏览器租户切换脚本通过
- [ ] `make check-tagged-build` 通过（L2/L3/kind/l4 套件可编译）
- [ ] 阶段 8 矩阵脚本/用例已就绪（可在 Linux 直接跑）

### CP4 @84h（S8，最终验收）

- [ ] CP3 全部重跑通过（最终提交 SHA）
- [ ] Linux：`make test-l2 L2_SHARD=1/3..3/3` 通过
- [ ] Linux：`AISEED_TEST_STRICT=1 make test-l3` 通过（或明确记录环境阻塞，不计为通过）
- [ ] 阶段 8 矩阵 §7 每格有证据文件路径
- [ ] `docs/adr/0103-tenant-identity-and-resource-governance.md` 状态/日期/验收证据已更新
- [ ] 最终提交满足 `changerecord` 与 `check-architecture`

---

## §6 提交拆分与消息模板

按可以独立验收的最小单元切分，每个提交自洽、可回滚、可跑绿；不要把 1421 个文件堆成一个提交。

**计划提交链（可按实际改动合并/细分）**：

| 提交 | 内容 | 附带文档 |
| --- | --- | --- |
| C1 | P0 止血（token scope、失败表、UI 预算） | 无强制 |
| C2 | 授权矩阵与残余路由收口 | `docs/reference/api.md` |
| C3 | 存储 scope 与迁移守卫 | `docs/reference/api.md`（若有契约变化） |
| C4 | 配额 reservation 闭环 | ADR-0103 阶段 5 证据 |
| C5 | 后台与流式租户上下文 | ADR-0103 阶段 6 证据 |
| C6 | 审计与可观测 | ADR-0103 阶段 7 证据 |
| C7 | 前端租户态 + 浏览器 | 无 |
| C8 | 阶段 8 验收证据与 ADR 收敛 | ADR-0103 状态/验收表 |

**消息模板**：

```text
fix(auth): enforce token impact in tenantRole middleware

Why: read-scope platform tokens with a tenant_admin membership could call
tenant management write routes (quotas, grants, members).
What: tenantRole now runs tokenAllowsImpact(requestToken(r), method, pattern)
before role checks; added negative matrix test.
Test: go test ./internal/server/api -run 'TenantRole|ReadsThatAct'
```

```text
feat(quota): close async reservation paths for model storage and batch jobs
test(store): guard tenant_local_accounts migration for legacy replay
chore(ui): stay within inline-help budget (96 -> 95)
docs(adr-0103): record phase-7 audit export and retention design
```

**提交前 30 秒检查**：
```bash
git diff --cached --check
git status --short        # 确认没有临时文件/日志/截图混入
# 命中 contract/decision 路径时确认同 diff 里有 docs 变更
grep -E '^(contract|decision)' scripts/change-record-rules.txt
```

---

## §7 阶段 8 双租户验收矩阵（逐格留证）

每格记录：操作步骤 → 请求/响应摘要 → 独立 DB 查询结果 → 日志/审计行 → 证据文件路径。**SKIP 不算通过**（`AISEED_TEST_STRICT=1` 会把缺依赖变失败）。

| # | 场景 | 操作 | 通过标准 | 证据 |
| --- | --- | --- | --- | --- |
| 1 | 同名资源隔离 | 租户 A、B 创建同名 model/deployment/benchmark/storage，各自读写 | A 只能看到/操作自己的；B 不受影响 | API 响应 + DB 行 |
| 2 | 跨租户直连 | 用 A 的会话访问 B 的资源 id（详情/删除/日志/终端/proxy） | 404（不泄漏存在性）或 403，无数据返回 | 请求日志 + 审计 |
| 3 | 会话与切换 | A→B 切换、旧 tab 重放、旧 cookie 重放 | 旧上下文失效或按新租户重授权，绝不回 A 数据 | 浏览器账本 + 抓包/网络日志 |
| 4 | 撤权即时生效 | 移除成员 / 收窄 grant / 降角色后立刻请求与长连接 | 下一条请求 403；SSE/WS 断开或重校验失败 | 请求时间线 + 服务端日志 |
| 5 | 配额硬上限 | 并发提交创建/扩容到上限 | 不超卖；reservation 一致；失败请求无残留配额 | DB 配额行 + 并发脚本输出 |
| 6 | 重启恢复 | 服务重启（含任务进行中），核对租户/配额/预留/审计 | 租户数据与配额恢复；无跨租户任务被拾取；审计链连续 | 重启前后查询 + 日志 |
| 7 | 审计与导出 | 租户 A 导出审计/用量；A 或平台管理员清理 | 导出只含 A 数据；清理范围正确；审计链可校验 | 导出文件 + 校验输出 |
| 8 | 观测隔离 | 查看指标、日志、事件流（SSE） | 租户标签不进入高基数指标；事件不串租户 | 指标查询 + 日志样例 |

**复用现有资产**：`test/e2e/tenant_switch_boundary.py`、`test/e2e/assistant_tenant_switch_browser.py`、`test/e2e/coverage/tenant-switch-boundary.json`、`test/e2e/browser-e2e-testing-standard.md`、`ui/tests/browser/*.py`。新增脚本按现有 `.mk`/coverage JSON 模式接入，产出证据路径登记到 ADR-0103 阶段 8 表。

---

## §8 风险与应急预案

| 风险 | 触发信号 | 处理 |
| --- | --- | --- |
| Linux/Docker 环境晚到 | 24h 前 `docker info` 失败或没有 Linux 主机 | 立即升级；调整顺序先在本地完成 S4–S7 代码与单测；L3/阶段 8 证据不能省，总工期 +1–2 天，ADR 保持「实施中」 |
| 全量门禁红（非本步引入） | 分片日志出现历史用例失败 | 用 `-run` 单例复现，判断是 flaky 还是回归；回归则先修再继续，不写跳过；每多一轮全量 +约 1 小时 |
| 架构预算回归 | `check_architecture.sh` 报某 max 键超限 | 修代码/删冗余；禁止直接改 `arch-constraints.txt` 放宽（需 `- 放宽` + Jira，不在本排期授权内） |
| 安全发现扩大 | S2 发现新的跨租户越权面 | 立即停下一步，先写负例修复；单次最多允许吸收 4 小时，超出则向排期汇报并重排检查点 |
| 范围蔓延 | 讨论 §288 的 14 项未决设计（租户删除、备份恢复、强隔离、公平调度等） | 记入二期清单，不进首期实现 |
| 浏览器环境缺失 | Playwright 不可用 | 阶段 8 第 3/7/8 格不能完成；本地用 Vitest/组件测试降级但不计为验收通过 |

---

## §9 执行日志模板（每步/每次门禁填一行，追加到同一文件）

```text
## 2026-12-28 HH:MM  S1 完成提交 C1 <sha>
- 改动文件: internal/server/api/auth.go, platform_limit_test.go, route_impact.go, ui/.../UpgradeRunDrawer.tsx
- L0: `go test ./internal/server/api -run 'TenantRole|ReadsThatAct'` PASS（日志 /tmp/...）
- L1: api -race 后台跑 → PASS（耗时 34m）
- 静态: hygiene PASS / architecture PASS / apiconv PASS / changerecord 生成 commit 时通过
- 未决/阻塞: 无
- 下一步: S2 清点 router.go 中的 managementAdmin 路由
```

---

## 附录 A 命令速查卡

```bash
export REPO=<repo> GATE=/tmp/aiseed-gate LOGS=/tmp/aiseed-runbook-logs

# 整理（门禁前）
cd "$REPO" && git status --short | head
git diff --check

# L0 定向
CGO_ENABLED=0 go test ./internal/server/auth ./internal/server/store ./internal/server/api \
  -run 'Tenant|Grant|Quota|Migration|PlatformLimit|PlatformToken|ReadsThatAct' -count=1

# L1 受影响包 + race（后台）
CGO_ENABLED=0 go test -race -timeout 40m \
  ./internal/server/auth ./internal/server/store ./internal/server/api \
  ./internal/server/proxy ./internal/server/planning > "$LOGS/race.log" 2>&1 &

# 静态门禁
./scripts/check_source_hygiene.sh && ./scripts/check_architecture.sh \
  && CGO_ENABLED=0 go run ./scripts/apiconv \
  && CGO_ENABLED=0 go run ./scripts/changerecord

# L2 全量（门禁工作树）三片 + UI 四片
cd "$GATE"
for i in 1 2 3; do ( pkgs=$(CGO_ENABLED=0 ./scripts/go_package_shard.sh $i/3 ./...) \
  && CGO_ENABLED=0 go test -count=1 -timeout 30m $pkgs > "$LOGS/go-$i.log" 2>&1 ) & done; wait
cd "$GATE/ui"
for s in 1/4 2/4 3/4 4/4; do TEST_SHARD=$s npm test > "$LOGS/ui-${s//\//-}.log" 2>&1 & done; wait

# 单例复现
CGO_ENABLED=0 go test -count=1 -v -run '^TestName$' ./internal/server/api

# 门禁工作树维护
git -C "$REPO" worktree add --detach "$GATE" <sha>
git -C "$GATE" checkout --detach <sha>
git -C "$REPO" worktree remove --force "$GATE"
```

## 附录 B 关键文件与参考

- 评审与问题定位：`reviews/2026-12-27-tenant-governance-review.md`
- ADR：`docs/adr/0103-tenant-identity-and-resource-governance.md`
- 测试分片：`scripts/go_package_shard.sh`、`scripts/go_test_shard.sh`、`test/l2/shard-weights.txt`
- 门禁：`scripts/check_architecture.sh`、`scripts/arch-constraints.txt`、`scripts/arch-constraints.md`、`scripts/change-record-rules.txt`、`scripts/changerecord/`、`scripts/check_source_hygiene.sh`、`scripts/apiconv/`
- CI 口径：`.github/workflows/ci.yml`（test 三片、checks、docker-suite L2 三片 + L3）、`.github/workflows/ui-check.yml`
- 关键实现：`internal/server/api/auth.go`（`tenantRole`/`managementAuth`）、`internal/server/api/router.go`、`internal/server/api/platform_*.go`、`internal/server/store/resource_grants.go`、`internal/server/store/migration_*.go`、`internal/server/api/nodes_list.go`
- 浏览器 e2e：`test/e2e/tenant_switch_boundary.py`、`test/e2e/assistant_tenant_switch_browser.py`、`test/e2e/browser-e2e-testing-standard.md`

---

*生成于 2026-12-27；执行中如检查点结论与排期不符，优先修改本文档的排期表并在 §9 日志记录原因，不要私改门禁口径。*
