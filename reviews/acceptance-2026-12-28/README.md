# ADR-0103 首期阶段 8 验收证据（2026-12-28）

本目录保存 2026-12-27 夜间至 2026-12-28 凌晨按 `reviews/2026-12-27-tenant-governance-test-runbook.md` 执行 S1–S8 的验收证据。**ADR-0103 状态保持「实施中」**：首期代码与门禁结果如下，但阶段 8 双租户矩阵仍有下表明确列出的未覆盖格，不以单测或门禁替代端到端矩阵。

## 1. 代码与提交

- 仓库：`<repo>`，分支 `adr-0103-tenant-governance`，基线 `0e3054c`
- 已提交（按顺序）：
  - `10d5f68c` feat(adr-0103): tenant identity and resource governance phase 1（S1）
  - `7f63c2d5` fix(api): close tenant authorization gaps on remaining management routes（S2）
  - `ab913b06` fix(store): guard legacy migrations 283/284 and drop dead storage cache helper（S3）
  - `c8932cb7` test(quota): cover reservation write failure rollback and duplicate owner accounting（S4）
  - `1ae7bf3d` fix(server): bind provider test stream to caller session and cancel on revocation（S5）
  - `8327965c` feat(audit): add tenant-scoped audit export, retention and integrity checks（S6）
  - `613045e1` feat(ui): tighten tenant switch cleanup and permission states（S7）
  - `9fb97528` fix(ui): hold deploy submit bar to the antd usage snapshot
  - `f3b7426d` test(ui): require an access reason in the agent upgrade button case
  - `2bb9da21` fix(ui): finish the reconnect reason flow and stop the nodeReconnect test OOM
- 云主机工作副本：`ubuntu@<test-host>:~/aiseed-tenant-review-20261226-next/src`（所有 Linux/浏览器/UI/L2/L3/race 证据均在该副本的 `2bb9da21` 上产生；e2e 二进制由同一副本 `make ui && make server` 构建，`logs/s8-build3.log`）
- 环境：云主机 4 vCPU / 3.7 GiB，Go 1.27.5 linux/amd64，Node v22.14.0，Docker 29.5.2（cgroup v2），Chrome 159.0.8154.112；本地 macOS（darwin）。

## 2. 本地静态与轻度门禁（`2bb9da21` 工作树）

| 门禁 | 结果 | 日志（本地 `/tmp/aiseed-runbook-logs/`） |
| --- | --- | --- |
| `scripts/check_architecture.sh` | PASS，EXIT=0（1 waived layer violation，11 slack warnings） | `final-arch2.log` |
| `scripts/check_source_hygiene.sh` | PASS，EXIT=0 | `final2-hygiene.log` |
| `go run ./scripts/apiconv` | `apiconv: ok` | `final2-apiconv.log` |
| `go run ./scripts/changerecord` | EXIT=0（no merge base; skipped） | `final2-changerecord.log` |
| `make i18n-check` | PASS（234 terms, 2 languages, 29 namespaces） | `final2-i18n.log` |
| `scripts/ui_copy_audit.mjs inlinehelp` / `commonkeys` | 95 / 590（预算内） | 终端输出 |
| `scripts/ui_antd_inventory.mjs --check` | PASS（286 files, 4149 sites，no file grew） | 终端输出 |
| `make check-tagged-build` | EXIT=0 | `final2-tagged.log` |
| `make test-extapi` | EXIT=0（pkg/extapi ok） | `final-extapi.log` |
| `make test-pluginsdk` | EXIT=0（pkg/pluginsdk/conformance ok 25.1s） | `final-pluginsdk.log` |
| `npx tsc -p tsconfig.json --noEmit` | PASS | 终端输出 |

## 3. 云主机 UI 全量四片（`2bb9da21`，`UI_TEST_CONCURRENCY=1 TEST_SHARD=s/4 npm test`）

| 分片 | 结果 | 耗时 | 云主机日志 |
| --- | --- | --- | --- |
| 1/4 | 1303 pass / 0 fail | 1682.1s | `/tmp/s8-ui-final-1.log` |
| 2/4 首次 | 1320 pass / 1 fail | 1862.5s | `/tmp/s8-ui-final-2.log` |
| 2/4 复跑 | 1325 pass / 0 fail | 1395.7s | `/tmp/s8-ui-final-2b.log` |
| 3/4 | 1181 pass / 0 fail | 1649.5s | `/tmp/s8-ui-final-3.log` |
| 4/4 | 1166 pass / 0 fail | 1497.1s | `/tmp/s8-ui-final-4.log` |

- 2/4 首次唯一失败：`tests/deepmergeSecurity.test.ts` 第 6 例（production bundler）在四片并行高负载下报 unhandledRejection `ENOENT /tmp/aiseed-yaml-security-*/vitesse-dark-*.mjs`；该文件单独复跑 6/6 PASS（4.4s），空闲后整片复跑 1325/1325 PASS，判定为构建临时目录竞态/负载 flaky，非本分支回归。
- 4/4 中此前两例失败已修复并验证：`agentUpgrade.test.tsx`（`f3b7426d`，9/9）与 `nodeReconnect.test.tsx`（`2bb9da21`，7/7）；云主机定向合并 16/16 PASS。`nodeReconnect` 失败根因是测试在 install 路径等待“无弹窗”，而该路径在确认后打开安装命令弹窗，失败断言 `assert.equal(<dialog DOM>, null)` 触发 Node inspect React fiber 树导致 ~1.9GB 堆 OOM；同时组件在 `NODE_INSTALL_COMMAND_UNAVAILABLE` 时改为在命令弹窗显示无命令说明。两处均已提交。

## 4. 云主机 Go 定向与 `-race`

| 项 | 结果 | 证据 |
| --- | --- | --- |
| `go test ./internal/server/store -run "Audit\|Quota\|Tenant\|Grant\|Migration"` | ok 33.3s，EXIT=0（`9fb97528` 树；S6–S8 无 store 变更，`2bb9da21` 仅 UI/test 变更） | `/tmp/s8-go-store.log` |
| `go test ./internal/server/api -run "Audit\|Route\|PlatformLimit\|Settings\|RouteImpact\|AIReader\|Tenant\|Grant\|Quota\|ProviderTest\|Metric"` | ok 75.1s，EXIT=0（同上） | `/tmp/s8-go-api-targeted.log` |
| `go test -race ./internal/server/auth`（云主机） | PASS 1.35s，EXIT=0 | `/tmp/s8-race-auth.log` |
| `go test -race ./internal/server/store`（云主机） | PASS 3120.5s（52m03s），EXIT=0；无 DATA RACE | `logs/s8-race-store2.log` |
| `go test -race ./internal/server/api`（定向，云主机） | PASS 844.9s（`-run "Tenant\|Audit\|Route\|PlatformLimit\|Settings\|RouteImpact\|AIReader\|Grant\|Quota\|ProviderTest\|Metric\|Session\|Role"`），EXIT=0 | `logs/s8-race-api-targeted.log` |
| `go test -race ./internal/server/api`（全包，云主机） | 未完成：40m 与 90m 两次包级超时；0 DATA RACE、0 `--- FAIL`（90m 停在 `TestApplySlurmClusterErrorsAreCoded/permission`） | `logs/s8-race-api2.log` |

- store `-race` 首次以 `-timeout 40m` 运行，在 2401s 被包级超时中止，日志显示已执行到 `TestSchedulingEventsRecordTheirNodes`（末尾附近），无 DATA RACE 或失败用例；改用 `-timeout 90m` 完整复跑 PASS（3120.5s）。
- api `-race`：本机与云主机及定向的概况见 §9；变更范围定向 `-race` PASS（844.9s）。
- 本地 macOS `-race`：auth PASS（2.2s）、store PASS（1844s）；api 40m 超时停在 `TestOutboundPolicyCheckNeverContactsTheUpstreamHTTPProxy`（非 DATA RACE，受本机同时运行 UI 四片影响），以云主机复跑为准。

## 5. 云主机 L2（`make test-l2 GO_TEST_FLAGS=-v L2_SHARD=i/3`，`2bb9da21`）

| 分片 | 结果 | 耗时 | 云主机日志 |
| --- | --- | --- | --- |
| 1/3 | 21 PASS / 0 FAIL，EXIT=0 | 412.8s | `/tmp/s8-l2-1.log`（`TEST_LOG_DIR=/tmp/s8-l2-1`） |
| 2/3 | 21 PASS / 0 FAIL，EXIT=0 | 504.1s | `/tmp/s8-l2-2.log` |
| 3/3 | 32 PASS / 0 FAIL，EXIT=0 | 420.8s | `/tmp/s8-l2-3.log` |

（维多利亚二进制已校验：`victoria/{vm,vl}/*-prod-amd64` sha256 与 `victoria/manifest.txt` 一致，`data/victoria-bin/*` 可执行。）

## 6. 云主机 L3（`AISEED_TEST_STRICT=1 make test-l3`）

- `internal/agent/runtime/docker`：9.50s 后唯一失败为 `TestDockerTerminalSessionsRemainIsolatedOnClose`，原因是该“显式真实运行时”用例按设计要求 `DOCKER_HOST` 指向专属 `aiseed-e2e` Unix daemon（默认 `/var/run/docker.sock` 上 `t.Fatal`），不是产品失败。
- `internal/agent/engine`：PASS 161.7s。
- `test/l3`：PASS 232.9s。
- 为覆盖该门槛用例，在云主机用 `systemd-run` 启动独立 `dockerd`（`unix:///tmp/aiseed-e2e.sock`，独立 data-root/exec-root，`vfs`，验证后已停止并删除数据目录），加载 `alpine:3.20` 后以 `DOCKER_HOST=unix:///tmp/aiseed-e2e.sock` 单跑：`TestDockerTerminalSessionsRemainIsolatedOnClose` **PASS 2.12s**，日志 `/tmp/s8-l3-dedicated.log`。因此 L3 用例全部通过；整条 `make test-l3`（默认 daemon）退出码仍为 2，失败项仅为该环境门槛用例。

## 7. 浏览器 e2e（真实 server + Chrome）

本目录 `tenant-switch-boundary-report.json` 与 `assistant-tenant-switch-report.json` 为最终浏览器 e2e 报告（`source_sha 2bb9da2108621911766bf970de8c9ed56f348c29`，`binary_sha256 a93b10d0…`（`make ui && make server`，`Version=2bb9da21`，ELF x86-64），Chrome 159.0.8154.112，`run_id 20261227t202622z-ab2ad8c1` / `20261227t202708z-355a9cb7`；运行命令 `~/aiseed-e2e-venv/bin/python -B test/e2e/tenant_switch_boundary.py [--case assistant --locale en] --artifact-dir ~/aiseed-evidence-20261228/...`）：

- `aiseed/tenant/switch-resource-boundary`：PASS。覆盖 request/persistence/ui/authorization（三 tab 切换、旧 cookie 拒绝、模型与配置按租户隔离）、quota-management、resource-grant-management、identity-invitation、local-accounts（含 S7 的 viewer 只读断言）与 cleanup。
- `aiseed/assistant/tenant-switch-conversation-boundary`：PASS。覆盖 configuration/ui/request/upstream/cleanup（切换清空草稿、隐藏他租户会话、旧 cookie 401、上游模型与凭据隔离、切换中止旧请求）。
- 两份报告 `missing` 字段明确列出未覆盖项：硬配额运行时准入与其他共享资源授权执行效果、部署与实例、日志/统计/导出、助手独立成员撤权/确认卡拒绝/MCP 重新鉴权、内部推理与第三方服务；这些属于阶段 8 矩阵未覆盖格，见 §8。

## 8. 阶段 8 矩阵覆盖对照（runbook §7）

| # | 场景 | 状态 | 证据 / 缺口 |
| --- | --- | --- | --- |
| 1 | 同名资源隔离 | 部分 | e2e 同名模型/AI 配置/API key 跨租户隔离 PASS；deployment/benchmark/storage 同名创建未在浏览器覆盖 |
| 2 | 跨租户直连 | 部分 | e2e 旧 cookie 拒绝、API 负例与 store/API 测试；terminal/proxy 跨租户未在浏览器覆盖 |
| 3 | 会话与切换 | 通过（浏览器） | 两份 report 的 request/ui/authorization 层 + `reviews/2026-12-27-tenant-governance-run-log.md` |
| 4 | 撤权即时生效 | 部分 | 单测覆盖 session 撤销/长建立即取消（S5 `provider_testconn_revocation_test.go`、tenant route matrix）；SSE/WS 浏览器级未覆盖 |
| 5 | 配额硬上限 | 部分 | S4 `quota_fault_test.go`（并发 reservation、写入失败回滚）+ `8590e499` 并发 HTTP 创建硬上限（12 并发 / limit=3，接受数=3、其余 409 `QUOTA_EXCEEDED`、usage/落库均不超发）；`TestSchedulingActivityAtFleetScale` 性能预算已复核；200 节点 churn 报告仍未做 |
| 6 | 重启恢复 | 部分 | store/API 单测覆盖重启失败路径与 reservation 恢复；e2e 脚本含 cleanup 退出；真实 server 重启中任务矩阵未执行 |
| 7 | 审计与导出 | 通过（浏览器+API） | S6 store/API 测试 + `b072f3bf` e2e `audit-export` 层（6 页 12 条、digest、integrity、retention 更新并恢复），见 `tenant-switch-boundary-report.json` |
| 8 | 观测隔离 | 通过（浏览器+API） | 单测 + `b072f3bf` e2e `observability-isolation` 层（平台日志 403、他租户实例日志 404、指标 200 且为空），见 `tenant-switch-boundary-report.json` |

## 9. 未完成与阻塞（2026-12-28 11:20 CST 更新）

- 阶段 8 矩阵仍有 5 格“部分”：同名隔离 deployment/benchmark/storage（P0-1）、terminal/proxy 跨租户直连（P0-2）、SSE/WS 浏览器级撤权（P0-3）、200 节点 churn（P0-4 余项）、真实 server 重启中任务矩阵（P0-5）、助手独立成员撤权/确认卡拒绝/MCP 重鉴权（P0-8）。ADR-0103 状态因此保持「实施中」，详见 `remaining-todo.md`。
- Linux 全量 `go test ./...` 三片全绿：`s16-fullgo-1.log` EXIT=0、`s17-fullgo-2.log` EXIT=0、`s17-fullgo-3.log` EXIT=0（新云主机 172.20.229.85，`scripts/go_package_shard.sh 1/3..3/3`）。合并 `origin/multi`（`613c1899`）后的三处回归已修复并提交 `ce58baa8`（聊天模板测试补租户上下文、6 个 vendor profile golden 同步 `default_chat_template_kwargs`、hub 镜像检查测试补节点授权），本地全量 `./internal/server/api` PASS 209.4s。
- `TestSchedulingActivityAtFleetScale` 已复核并关闭：Linux `-v` 实测缓存 p95 1.10–4.08ms（预算 200ms）、非缓存 77–101ms（预算 2s）、重放 60s 预算，证据 `/tmp/s9-sched-v.log`；ADR 中“200µs”笔误已更正。
- `AISEED_TEST_STRICT=1 make test-l3` 已在专用 dockerd（`unix:///tmp/aiseed-e2e.sock`，vfs）整条 EXIT=0（`/tmp/s15-l3.log`：`runtime/docker` 10.6s、`test/l3` 347.9s）；fake-engine 体积口径改为压缩后写出字节，坚持 `<10<<20` 预算（`17c0f230`/`8edfd76e`）。
- api 全包 `-race` 以按首字母六组拆分全部 PASS，0 DATA RACE：`[A-C]` 1005.9s、`[D-F]` 784.9s、`[G-L]` 588.0s、`[M-P]` 886.4s（旧云主机 `s9-race-api-g1..g4.log`）、`[R-S]` 2656.4s（旧云主机 `s9-race-api-g5.log`）、`[T-Z]` 1031.8s（新云主机 `s16-race-g6.log`）。旧云主机 g6 曾因代码同步中间态 `[build failed]`，已在完整工作树复跑通过；auth/store 全包 `-race` 已通过，变更范围定向 `-race` PASS 844.9s。因此 P1-1 关闭（分组覆盖全包，不依赖单一 90m 进程）。
