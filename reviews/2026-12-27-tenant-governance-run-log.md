# ADR-0103 夜间执行日志（对应 runbook §9）

- 仓库：`<repo>`（分支 `adr-0103-tenant-governance`）
- 日志目录：`/tmp/aiseed-runbook-logs/`
- 云主机：`ubuntu@<test-host>`（已清理磁盘：根盘 22G 可用）

## 2026-12-27 23:45  S0 基线冻结
- 基线快照：`/tmp/aiseed-baseline-status.txt`（1425 行：4 D / 1242 M / 179 ??）、`/tmp/aiseed-baseline.patch`、`/tmp/aiseed-baseline-untracked.txt`、`/tmp/aiseed-baseline-untracked.tgz`
- 环境：darwin/arm64 10 核 16G，go1.26.11（模块内）/ node 22.23.4 / npm 10.9.9；本地无 Docker、无 Chrome/Playwright；`ui/node_modules`、`internal/server/webui/dist` 已就绪
- 云主机：4C/3.6G，go1.27.5、node 22.14.0、docker 29.5.2、`/usr/bin/google-chrome`、`~/aiseed-e2e-venv`（playwright）；磁盘由 100% 用到 68%（释放 go build cache ~19G、journal 2.6G→200M）
- 已知红项确认：`internal/server/api` 编译失败（`ErrorNodeInstallCommandUnavailable` 未定义）；`platform_limit_test.go` 表 20 条 vs 实现 21+ 条；`ui_copy_inline_help_refs` 96/95；另发现 `ui_common_locale_keys` 592/590（工作区新增 `terminalPage.*` 两键超顶格）
- 静态：`check_architecture.sh` 通过（1 waived / 11 slack warnings）

## 2026-12-27 23:55  S1 进行中
- 改动文件：`internal/server/api/errors.go`、`auth.go`、`router.go`、`platform_limit.go`、`platform_limit_test.go`、`platform_limit_routes_test.go`、`platform_node_operations_test.go`、`platform_capability.go`、`terminal.go`、`terminal_preflight.go`（新）、`store_aliases.go`（新）、`dashboard_attention.go`、`scheduling_overview.go`、`auth_local_accounts.go`、`platform_local_accounts.go`、`instance_launch_facts.go`、`tenant_role_token_scope_test.go`（新）、`internal/server/aihelper/route_impact.go`、`internal/server/aihelper/apidocs_gen.go`（make api-docs 重生成）、`internal/server/api/router_inventory_test.go`、`docs/reference/api.md`、`ui/src/pages/TerminalPage.tsx`、`ui/src/components/agentUpgrades/UpgradeRunDrawer.tsx`、`ui/src/i18n/locales/{zh,en}/{common,nodes}.json`
- 关键修复：
  1. `tenantRole` 中间件在角色判定前加 `tokenAllowsImpact` 校验，只读平台令牌写租户接口 403 `PLATFORM_TOKEN_READ_ONLY`
  2. `platform_limit` 覆盖 22 条（新入表 `install-command`、`host-terminal`、`kube/clusters/{uuid}/rollout`），`SensitiveTokenGET` 补 `install-command` + `host-terminal`；`aihelper` 影响分类把 `GET /nodes/{uuid}/install-command` 列为 Forbidden
  3. 架构预算回位：`ui_copy_inline_help_refs` 95、`ui_common_locale_keys` 590（`terminalPage` 迁 `nodes.json`）、`api_opaque_response_fields` 45（具名 `terminalPreflightView`）、`files_over_600` 8（`terminal.go` 拆分）、`api_store_import_files` 171（`store_aliases.go` 集中别名）
- L0：`go build ./internal/server/...` PASS；`go vet ./...` PASS；定向 `TestTenantRoleWriteRoutesRefuseReadScopePlatformTokens` 等 PASS（`s1-api-targeted*.log`、`s1-targeted3.log`）；`go test ./internal/server/api -count=1` PASS（204s，`s1-api-full2.log`）；`aihelper` PASS（`s1-aihelper.log`）
- 静态：`i18n-check` PASS；`ui_copy_audit inlinehelp` 95 / `commonkeys` 590；`check_architecture.sh` PASS（6m48s，`s1-arch3.log`，EXIT=0，`api_store_import_files` 171/172）；`apiconv` ok；`go vet ./...` PASS
- 提交：`10d5f68`（分支 `adr-0103-tenant-governance`，基线工作树 + S1 修复合并提交；基线快照保留在 `/tmp/aiseed-baseline.patch`）
- 未决/阻塞：本地无 Docker/Playwright，L2/L3/浏览器需云主机；`-race` 尚未跑
- 下一步：S2 授权矩阵收口（catalog-template、images 节点动作口径、grant 包含语义统一、capability 覆盖复核）

## 2026-12-28 00:30  S2 授权矩阵收口
- `catalog-template` 导出升为 `tenantRole(operator)`；六条 image 节点动作（sync / sync probe / sync retry / cancel / DELETE / inspect）统一 `tenantRole(operator) + nodeGrant("use")`；`router.go` 的 `nodeGrant` 改字面量并去掉 store import
- 测试：`tenant_route_authorization_matrix_test.go` 补行 + 新增 `TestImageNodeActionsRequireOperatorRoleAndNodeUseGrant`；`tenant_role_token_scope_test.go` 只读令牌负例补 image/catalog-template；`image_route_fixture_test.go` 新增 `grantImageTestNode`（已注册则复用）并在三个图片夹具使用
- 验证：定向 PASS（`s2-targeted*.log`、`s2-api-targeted3.log` 11.8s）、`internal/server/api` 全量 PASS（208s，`s2-api-full.log`）、`check_architecture.sh` EXIT=0（`s2-arch.log`）、`docs/reference/api.md` 同步
- 提交：`7f63c2d5 fix(api): close tenant authorization gaps on remaining management routes`

## 2026-12-28 00:35  S3 存储 scope 与迁移
- 迁移 283/284（`tenant_local_accounts.go`、`tenant_local_account_status.go`）加 `HasTable(&User{})` 守卫，空库/新装重放不再失败
- 删除 `storage_cache_status.go` 测试专用包装 `fillStorageCaches`，`storage_cache_usage_test.go` 改调 `fillStorageCachesForTenant`
- 验证：`./internal/server/store` 全量 PASS（42.8s，`s3-store-full2.log`）；迁移重放/遗留用例（`s3-migrations.log`）；auth/api `Tenant|Scope` 定向 PASS（`s3-scope.log`）
- 提交：`ab913b06 fix(store): guard legacy migrations 283/284 and drop dead storage cache helper`

## 2026-12-28 00:40  S4 配额 reservation 闭环
- 新增 `internal/server/store/quota_fault_test.go`：SQLite 触发器注入 reservation 写入失败（部署 0 行 / reservation 0 行 / usage 0，移除触发器后重试 running=1）；8 并发同 owner 同维度 pending reservation 只计 1，另一 owner 43 被硬拒
- 验证：`TestQuota*` store PASS（1.4s，`s4-store-quota.log`）；api `Quota|Reservation|Batch|Benchmark|Storage` PASS（151s，`s4-api-quota.log`）
- 提交：`c8932cb7 test(quota): cover reservation write failure rollback and duplicate owner accounting`

## 2026-12-28 00:55  CP1 @24h 进行中
- `go vet ./...` PASS（`cp1-vet.log`，VET=0）；`check_source_hygiene.sh` PASS（`cp1-hygiene.log`，HYGIENE=0）；`apiconv` ok（`cp1-apiconv.log`）；`go build ./...` PASS
- Go 三片（门禁工作树 `ab913b06`）：shard1/2/3 均 EXIT=1，失败包全部为 darwin 环境限制（`agent/ptyio` macOS 行尾、`agent/runtime/{docker,kube}` 依赖 GNU `stat -c`、`udocker*` 缺 `bin/proot-*-static-nofd` 与 runtime-assets、`storagemount` 对 `/private/var` 软链接判定、`integrationtest/lifecycle` 端口占用、`agent/engine` 需要 linux/amd64 运行时）；与本次改动无关，Linux 上复跑（`cp1-go-shard-{1,2,3}.log`）
- `check_architecture.sh` 在门禁工作树因沙箱环境异常（`/tmp` 下 `grep` 被拒 + `store_list_nodes_callers` 测空）返回 ARCH=1；在 S1/S2 同提交树已 EXIT=0，待在主工作树/恢复后复跑（`cp1-arch.log`）
- 进行中：`cp1-race.log`（auth/api/store `-race`）；UI 四片（`cp1-ui-*.log`）

## 2026-12-28 01:00  S5 后台与流式租户上下文（进行中）
- 缺口定位：5 个 SSE 处理器中 `ai.go`/`events.go`/`logs.go`/`plugins_logs.go` 均有会话重校验/撤销事件，仅 `provider_testconn.go` 的 `streamConnectionTest` 未绑定会话生命周期
- 修复：`streamConnectionTest` 在已有管理会话时用 `watchManagementCall` 包住连接测试 `run(ctx, report)`，撤销/切租户即取消；新增 `provider_testconn_revocation_test.go`（删除 session 后连接测试 ctx 被取消、流不输出 done 帧）
- 其余长连接复核：terminal WS（`bridgeTerminal` 1s ticker + `management-session`/`tenant-grant` 订阅 + `managementStreamAllowed` + 节点 terminal grant + 容器授权复查）、MCP（`watchManagementCall` + `mcpEnabled`）、AI ask（`watchManagementCall` + ticker）、events（租户可见性过滤 + ticker）、assistant（`aitasks`/`aicontext` 全走 `*ForTenant`）；MCP/助手/终端/SSE 已有负例矩阵见 `tenant_stream_revocation_test.go`、`auth_session_stream_test.go`、`tenant_event_scope_test.go`、`tenant_route_authorization_matrix_test.go`
- 测试：`TestProviderTestStreamCancelsWhenCallerRevoked` 等 provider 测试 PASS（3.2s）
- 提交：`1ae7bf3d fix(server): bind provider test stream to caller session and cancel on revocation`

## 2026-12-28 01:15  S6 审计与可观测
- 改动文件：`internal/server/store/audit.go`（链锚点 `audit.chain_anchor`、`loadAuditAnchor`/`saveAuditAnchorTx`、`VerifyAuditChain` 加锁+锚点校验、`VerifyTenantAuditIntegrity`、`ExportAuditEventsForTenant`+`aiseed.audit.export.v1` digest、`AuditRetention`/`SetAuditRetention`/`SweepAuditRetention`（清理链前缀+写 `audit.retention.prune` 事件））、`settings_keys.go`（`SettingAuditRetention`）、`app/maintenance.go`（保留循环调用 `SweepAuditRetention`）、`api/operator_events.go`（`tenantAuditIntegrity`/`exportTenantAudit`/`getAuditRetention`/`putAuditRetention`）、`api/router.go`（4 条新路由）、`api/node_admission.go`（`hideOwnRouteSettings`）、`api/provider.go`（`putSetting` 拒绝 `audit_retention` → 400 `SETTING_HAS_OWN_ROUTE`）、`router_inventory_test.go`、`platform_limit_routes_test.go`、`aihelper/route_impact.go` + `apidocs_gen.go`（`make api-docs` 重生成）、`docs/reference/api.md`、`store/session_test.go`（测试夹具 AutoMigrate `Setting`）
- 新增测试：`store/audit_retention_test.go`（4 例：清理前缀+锚点+链可验证+篡改报错；全部裁尽仍可验证；租户导出分页/隔离/篡改检测；8 并发追加 40 条单链）、`api/audit_export_test.go`（viewer 导出分页与跨租户排除、篡改后 `verified:false`+`first_mismatch_id`；`PUT /audit/retention` 需 admin、写 `audit.retention.update` 审计、非法值 400、`PUT /settings/audit_retention` 400 且 `GET /settings` 不暴露）
- L0：`go build ./...` PASS；`go vet`（store/api/app/aihelper）PASS；`go test ./internal/server/store -run Audit` PASS；`go test ./internal/server/api -run 'Audit|Route|PlatformLimit|Settings|RouteImpact|AIReader|Dynamic'` PASS（22.6s）；`go test ./internal/server/aihelper` PASS；`make api-docs` 后 `aihelper` PASS
- 静态：`check_source_hygiene.sh` PASS（HYGIENE=0）；`check_architecture.sh` PASS（S6 提交树，`s6-arch.log`，ARCH=0，含 11 slack warnings）
- 指标：`api/metrics.go` 只按 `tenant_id` 标签过滤，未新增租户标签
- 提交：`8327965c feat(audit): add tenant-scoped audit export, retention and integrity checks`

## 2026-12-28 01:22  S7 前端租户态与权限界面
- `tenantContext.tsx`：新增 `role`/`canWrite`/`switching`，`tenantRoleAllowsWrite`（仅 `tenant_viewer` 不可写，未知角色保守放行、服务端为准），`switchTenant` 同租户/并发防抖并在失败时复位；导出 `useTenantRole()`、`useTenantCanWrite()`（无 Provider 时默认允许，旧页面测试不受影响）；`TenantSwitcher` 切换中禁用并 toast 失败；`tenant.json`（en/zh）新增 `switchFailed`/`readOnly`
- 只读 UI 覆盖：`APIKeysPage`、`ModelsPage` + `OnlineCatalog`（注册/下载/复制/更多操作）、`CloudProvidersPage`（新增/同步/行操作/卡片添加入口）、`DeploySubmitBar`（只读提示替代部署/克隆）、`DeploymentLifecycleActions`、`ImagesPageOverview`（目录同步/上传/导入）、`NetworksPage`（新建）、`EvaluationsPage`（新建）
- 测试：新增 `ui/tests/tenantPermissions.test.tsx`（角色矩阵、viewer 隐藏部署按钮并显示只读提示、operator 保留按钮、无 Provider 默认放行）；本地 `tenantPermissions/tenantSwitcher/inferenceKeysPage/modelsPagedList/modelRegisterStorage/networkManagement/benchmarkWizard/deploySubmitValidation` 共 100/100 PASS；`npx tsc -p tsconfig.json --noEmit` PASS；`make i18n-check` PASS；`ui_copy_audit inlinehelp=95 commonkeys=590`
- e2e 扩展：`test/e2e/tenant_switch_boundary.py` 在 viewer 浏览器上下文断言 `/models` 无 Register 按钮、operator 可见，并在恢复 viewer 会话后复查仍为只读
- 提交：`613045e1 feat(ui): tighten tenant switch cleanup and permission states`
- 进行中：云主机重建 S7 UI/二进制（`/tmp/s8-build.log`），随后重跑 UI 四片、L2/L3 与浏览器 e2e

## 2026-12-28 01:22  CP1/CP2 记录（本地部分）
- `-race`（auth/api/store，darwin 本机）：auth PASS（2.175s）、store PASS（1844s）；api FAIL 为 `-timeout 40m` 超时（栈停在 `TestOutboundPolicyCheckNeverContactsTheUpstreamHTTPProxy`，非 DATA RACE，受同时运行的 UI 四片/高负载影响）；需在 Linux 云主机单独复跑 api `-race`
- 新增 diff 无 `TODO`/`FIXME`（`git diff 0e3054c..HEAD` 检查）
- 缺口：`cp1-ui-*.log` 四片在沙箱异常期失败，需云主机重跑；Go 三片 darwin 失败项需 Linux 复跑

## 2026-12-28 02:15  S8 云主机验证（进行中）
- `ui/tests/nodeReconnect.test.tsx` OOM 根因：`confirmRecovery` 在 install 路径等待“无弹窗”，但确认后打开的是安装命令弹窗，`waitFor` 每轮 `assert.equal(<dialog DOM>, null)` 失败时 Node 为构造错误信息 inspect 了这个 jsdom 元素，React fiber 挂在元素自有属性上导致堆涨到 ~1.9GB OOM。修复：`submitReason` 只负责填原因并提交，SSH 路径用 `queryAllByRole("dialog").length === 0` 断言关闭，install 路径断言只剩 1 个弹窗；`NodeReconnectButton` 收到 `NODE_INSTALL_COMMAND_UNAVAILABLE` 时在命令弹窗里显示无命令说明而不是探测失败 toast（单测 mock 该错误码）。本地与云主机 7/7 PASS（2.2s），`agentUpgrade` 9/9、合并 16/16 云主机 PASS。提交 `2bb9da21 fix(ui): finish the reconnect reason flow and stop the nodeReconnect test OOM`
- 本地门禁：`make test-extapi` EXTAPI=0；`make test-pluginsdk` PLUGINSDK=0；`tsc --noEmit` PASS；`i18n-check` PASS；`check_architecture.sh` 在 `2bb9da21` 上复跑（`final-arch2.log`，进行中）
- 云主机：rsync 到 `~/aiseed-tenant-review-20261226-next/src`（`git checkout -- secrets`，仅余未跟踪 `e2e-artifacts/`）；补齐 `victoria/{vm,vl}/*-prod-amd64`（sha256 与 `manifest.txt` 一致，`data/victoria-bin/*` `--version` 正常）
- 云主机 UI 四片（`2bb9da21`，`UI_TEST_CONCURRENCY=1`，`/tmp/s8-ui-final-{1..4}.log`）：shard1 1303 ok / 0 fail（1682s，EXIT 0）、shard3 1181 ok / 0 fail（1649s，EXIT 0）、shard4 1166 ok / 0 fail（1497s，EXIT 0）；shard2 1320 ok / 1 fail（1863s，EXIT 1）：`deepmergeSecurity.test.ts` 第 6 例 `production bundler uses the patched merge...` 报 unhandledRejection `ENOENT /tmp/aiseed-yaml-security-*/vitesse-dark-*.mjs`（四片并行高负载下的 vite 构建/临时目录竞态），单独复跑该文件 6/6 PASS（4.4s），正在单独复跑 shard2（`/tmp/s8-ui-final-2b.log`）
- 进行中：云主机 `-race`（auth/store/api）、`make test-l2 L2_SHARD=1/3..3/3`、`AISEED_TEST_STRICT=1 make test-l3`、最终二进制重建与 e2e 复跑、ADR-0103 阶段 8 证据归档

## 2026-12-28 03:13  S8 门禁汇总（部分结果）
- 本地静态门禁（`2bb9da21` 工作树）：`check_architecture.sh` ARCH=0（1 waived / 11 slack warnings，`final-arch2.log`）；`check_source_hygiene.sh` HYGIENE=0；`apiconv: ok`；`changerecord` 跳过（无 merge base）EXIT=0；`make i18n-check` PASS（234 terms/29 namespaces）；`ui_copy_audit inlinehelp=95 commonkeys=590`；`ui_antd_inventory --check` PING（286 files/4149 sites，usage shrank 提示）；`make check-tagged-build` TAGGED=0；`make test-extapi` EXTAPI=0；`make test-pluginsdk` PLUGINSDK=0
- 云主机 UI 四片（`2bb9da21`）：shard1 1303 ok/0 fail、shard3 1181 ok/0 fail、shard4 1166 ok/0 fail；shard2 首跑 1320 ok/1 fail（`deepmergeSecurity` bundler 临时目录 ENOENT，高负载下 flaky），单独复跑 shard2 `1325 ok / 0 fail`（1395s，`/tmp/s8-ui-final-2b.log`，EXIT 0）
- 云主机 `-race`：auth PASS（1.35s，`s8-race-auth.log`）；store 运行中（`s8-race-store.log`，已 22m）；api 待 store 结束后自动开始（`s8-race-api.log`）
- 云主机 L2：已启动 shard 1/3（`/tmp/s8-l2-1.log`，`TEST_LOG_DIR=/tmp/s8-l2-1`）；shard 2/3、3/3 待 race store 释放 CPU 后启动

## 2026-12-28 04:23  S8 云主机 L2/L3/race 进展
- L2 三片全部通过（`2bb9da21`）：shard1/3 21 PASS 412.8s EXIT=0；shard2/3 21 PASS 504.1s EXIT=0；shard3/3 32 PASS 420.8s EXIT=0（日志已复制到 `reviews/acceptance-2026-12-28/logs/s8-l2-{1,2,3}.log`）
- L3：`AISEED_TEST_STRICT=1 make test-l3` → `internal/agent/runtime/docker` 唯一失败为环境门槛用例 `TestDockerTerminalSessionsRemainIsolatedOnClose`（要求 `DOCKER_HOST` 为专属 `aiseed-e2e` Unix daemon，默认 socket 上 `t.Fatal`）；`internal/agent/engine` PASS 161.7s，`test/l3` PASS 232.9s。用 `systemd-run` 起独立 dockerd（`unix:///tmp/aiseed-e2e.sock`，独立 data-root/exec-root，vfs，验证后已停止删除）并加载 `alpine:3.20` 后单跑该用例 PASS 2.12s（`logs/s8-l3-dedicated.log`）；整条 make 退出码仍为 2（仅此环境门槛用例）
- `-race`（云主机）：auth PASS 1.35s；store 与 api 首轮以 `-timeout 40m` 均在 2401s 被包级超时中止（store 停在末尾 `TestSchedulingEventsRecordTheirNodes`，api 停在 `TestTemplateUploadOfOfficialCatalog`，均无 DATA RACE/失败用例）；已分别改用 `-timeout 90m` 复跑（`s8-race-store2.log` 已 ~50m，`s8-race-api2.log` 运行中）
- 证据日志已复制到 `reviews/acceptance-2026-12-28/logs/`；说明文档 `reviews/acceptance-2026-12-28/README.md` 已写（race 与 e2e 最终数字待补）

## 2026-12-28 04:30  S8 收尾进展
- 云主机 `go test -race -count=1 -timeout 90m ./internal/server/store` 复跑 PASS（3120.5s，`RACE_STORE2=0`，无 DATA RACE，`logs/s8-race-store2.log`）
- 云主机 `make ui && make server` 在 `2bb9da21` 重建成功（`BUILD3=0`，`bin/aiseed` ELF x86-64，`Version=2bb9da21`，`logs/s8-build3.log`）
- 浏览器 e2e 在 `2bb9da21` 重跑均 PASS：`tenant_switch_boundary.py`（`run_id 20261227t202622z-ab2ad8c1`）与 `--case assistant --locale en`（`20261227t202708z-355a9cb7`）；新 report.json 已覆盖 `reviews/acceptance-2026-12-28/*-report.json`（`source_sha 2bb9da21`，`binary_sha256 a93b10d0…`，Chrome 159.0.8154.112）；脚本日志 `logs/s8-e2e-{tenant,assistant}2.log`
- `-race api` 首轮 40m 超时（`TestTemplateUploadOfOfficialCatalog`），已改 `-timeout 90m` 复跑（`s8-race-api2.log`，04:12 起，进行中）

## 2026-12-28 05:45  S8 最终状态
- api `-race`：变更范围定向（`Tenant|Audit|Route|PlatformLimit|Settings|RouteImpact|AIReader|Grant|Quota|ProviderTest|Metric|Session|Role`）PASS 844.9s（`logs/s8-race-api-targeted.log`）；全包 `-timeout 90m` 复跑在 5401.6s 仍包级超时（停在 `TestApplySlurmClusterErrorsAreCoded/permission`），`0 DATA RACE`、`0 --- FAIL`；连同本机 40m、云主机首轮 40m，全包 api race 三次均超时，明确记为未完成项，不记为通过
- ADR-0103 已更新并提交：`58c2a7f6 docs(adr-0103): record phase-8 overnight acceptance evidence`、`276540e1 docs(adr-0103): record the api race outcome and remaining verification gap`；状态保持「实施中」，阶段 8 矩阵未覆盖格与未完成项（deployment/benchmark/storage 同名、terminal/proxy、SSE/WS 浏览器撤权、硬配额 HTTP 压测、重启中任务、浏览器级审计导出/观测、完整 go test、api 全包 race、L3 默认 daemon 门槛）均写明
- 证据归档：`reviews/acceptance-2026-12-28/README.md`、两份最终 `*-report.json`（`source_sha 2bb9da21`，`binary_sha256 a93b10d0…`）、`logs/`（UI 四片 5 份、L2 3 份、L3 2 份、race auth/store/apis 3 份、定向 Go 2 份、e2e 2 份、build 1 份）
- 云主机：已停止专属 dockerd 并删除其数据目录；无遗留 fetch/victoria/测试进程；工作副本 `~/aiseed-tenant-review-20261226-next/src` 在 `2bb9da21`（docs 提交未同步，仅文档）

## 2026-12-28 07:15  剩余待办清单
- 新增 `reviews/acceptance-2026-12-28/remaining-todo.md`：按 P0（阶段 8 矩阵 7 个“部分”格 + 助手侧 missing 项）、P1（api 全包 -race 分片、Linux 全量 go test、L3 整条 EXIT=0、规模性能复核、ADR 旧快照口径）、P2（worker 读取审计结论、状态翻转、证据归档、slack 收紧、云主机清理）排序，附完成判定条件。

## 2026-12-28 07:38  继续执行剩余待办
- ADR 旧快照已清理并提交 `6b307f58`：历史段落明确以 2026-12-28 验收节为准，未翻转 ADR 状态。
- 端到端 P0 扩展暂未执行：当前运行环境可读源码仓库但不可写，未伪造新增证据；现有缺口仍为 deployment/benchmark/storage 同名隔离、terminal/proxy、SSE/WS 撤权、配额压测、重启恢复、审计导出、观测隔离及 assistant missing 项。
- 专用 daemon 下重跑 L3：docker runtime/engine 通过；`test/l3` 失败于 `TestFakeEngineImageSmoke`，fake-engine 保存镜像 11,473,408 bytes，超过测试要求 `<10 MiB`，不是租户逻辑失败。
- Linux `TestSchedulingActivityAtFleetScale` `go test -count=5` EXIT=0（162.615s），但测试未输出 p95 明细，README 已记录为“执行通过、统计尚待显式归档”。
- README 已更新对应 L3 与性能复核状态；ADR 状态保持实施中。
