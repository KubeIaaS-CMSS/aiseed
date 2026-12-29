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

## 7. 早期浏览器 e2e（真实 server + Chrome）

本节记录早期快照 `2bb9da2108621911766bf970de8c9ed56f348c29` 的结果（server SHA-256 `a93b10d0…`，Chrome 159.0.8154.112，`run_id 20261227t202622z-ab2ad8c1` / `20261227t202708z-355a9cb7`）；较新报告和工作树验证见 §10–11。

- `aiseed/tenant/switch-resource-boundary`：PASS。覆盖 request/persistence/ui/authorization（三 tab 切换、旧 cookie 拒绝、模型与配置按租户隔离）、quota-management、resource-grant-management、identity-invitation、local-accounts（含 S7 的 viewer 只读断言）与 cleanup。
- `aiseed/assistant/tenant-switch-conversation-boundary`：PASS。覆盖 configuration/ui/request/upstream/cleanup（切换清空草稿、隐藏他租户会话、旧 cookie 401、上游模型与凭据隔离、切换中止旧请求）。
- 两份报告 `missing` 字段明确列出未覆盖项：硬配额运行时准入与其他共享资源授权执行效果、部署与实例、日志/统计/导出、助手独立成员撤权/确认卡拒绝/MCP 重新鉴权、内部推理与第三方服务；这些属于阶段 8 矩阵未覆盖格，见 §8。

## 8. 阶段 8 矩阵覆盖对照（runbook §7）

| # | 场景 | 状态 | 证据 / 缺口 |
| --- | --- | --- | --- |
| 1 | 同名资源隔离 | 通过（浏览器+API） | e2e 同名模型/AI 配置/API key + `same-name-runtime-resources` 层（同名部署/实例与同名评测跨租户隔离，存储同名 409、授权隔离，跨租户详情 404） |
| 2 | 跨租户直连 | 通过（浏览器） | `terminal-and-proxy-direct-access` 层：terminal WS 握手被拒且准入 404（同缺失 UUID）、pull-proxy 404；授权侧 200/101 |
| 3 | 会话与切换 | 通过（浏览器） | 两份 report 的 request/ui/authorization 层 + `reviews/2026-12-27-tenant-governance-run-log.md` |
| 4 | 撤权即时生效 | 通过（浏览器） | `stream-revocation` 层：浏览器 SSE `/events` 与容器 terminal WS 在 membership 锁定后 892.8ms 内关闭（预算 5s），无后续消息、会话 401 |
| 5 | 配额硬上限 | 部分 | S4 `quota_fault_test.go`（并发 reservation、写入失败回滚）+ `8590e499` 并发 HTTP 创建硬上限（12 并发 / limit=3，接受数=3、其余 409 `QUOTA_EXCEEDED`、usage/落库均不超发）；阶段 2 200 节点/100 churn/2 rounds 正式 PASS，200 deployments 均 running、掉线重连 0、heartbeat stale 0、GET /deployments p99=97ms、server 峰值 RSS 386MiB/预算 2048MiB、churn CPU 36.2s/预算 600s，见 `fleet-churn-200-report.md`；配额矩阵仍待其他余项闭环 |
| 6 | 重启恢复 | 部分 | 真实进程已验证运行中部署配额保持、评测恢复与双租户隔离，以及 GPU 租约中断状态的启动收敛。仍需核对 Batch、模型传输、任务审计的重启证据，见 §10–11。 |
| 7 | 审计与导出 | 通过（浏览器+API） | S6 store/API 测试 + `b072f3bf` e2e `audit-export` 层（6 页 12 条、digest、integrity、retention 更新并恢复），见 `tenant-switch-boundary-report.json` |
| 8 | 观测隔离 | 通过（浏览器+API） | 单测 + `b072f3bf` e2e `observability-isolation` 层（平台日志 403、他租户实例日志 404、指标 200 且为空），见 `tenant-switch-boundary-report.json` |

## 9. 2026-12-28 12:55 CST 阶段快照

- 阶段 1（P0-1 / P0-2 / P0-3）已完成扩展并通过正式 e2e，代码与证据尚未 commit，等待用户评审：新云主机 `<test-host>` 上以 fake-agent 真实节点、真实部署/实例、真实容器 terminal WebSocket、pull-proxy 与 SSE `/events` 运行 `test/e2e/tenant_switch_boundary.py --artifact-dir ~/aiseed-evidence-stage1/final`，`status: PASS`、`run_id: 20261228t035235z-2a265dc1`、`source_sha: 173f01e7e0df10fa9252e53a564f5afbe5eda096`，报告已归档为 `tenant-switch-boundary-report.json`。
- 阶段 2 已完成 P0-4 的 200 节点正式验证：在 `<test-host>` 使用 amd64 VictoriaMetrics/VictoriaLogs bundle 后，200 节点、100 churn、2 rounds PASS（200 deployments 均进入 running、掉线重连 0、heartbeat stale 0、GET /deployments p99=97ms、server 峰值 RSS 386MiB/预算 2048MiB、churn CPU 36.2s/预算 600s），证据见 `fleet-churn-200-report.md`。P0-5 的真实 server 重启 smoke 也在 Linux x86_64 PASS（同 SQLite API key 持久化、PID 变更、健康恢复、非法 token 401），但 deployment/benchmark/reservation 任务收敛与 reservation 状态机明确为 `NOT_COVERED`，因此 P0-5 仍不能标记通过。
- 阶段 8 矩阵仍有 3 格“部分”：P0-4 200 节点 churn、P0-5 真实 server 重启任务矩阵、P0-8 助手独立成员撤权/确认卡拒绝/MCP 重鉴权；对应 P2-2/P2-3 的最终状态翻转与报告重生成未做。ADR-0103 状态因此保持「实施中」，详见 `remaining-todo.md`。
- Linux 全量 `go test ./...` 三片全绿：`s16-fullgo-1.log` EXIT=0、`s17-fullgo-2.log` EXIT=0、`s17-fullgo-3.log` EXIT=0（新云主机 <test-host>，`scripts/go_package_shard.sh 1/3..3/3`）。合并 `origin/multi`（`613c1899`）后的三处回归已修复并提交 `ce58baa8`（聊天模板测试补租户上下文、6 个 vendor profile golden 同步 `default_chat_template_kwargs`、hub 镜像检查测试补节点授权），本地全量 `./internal/server/api` PASS 209.4s。
- `TestSchedulingActivityAtFleetScale` 已复核并关闭：Linux `-v` 实测缓存 p95 1.10–4.08ms（预算 200ms）、非缓存 77–101ms（预算 2s）、重放 60s 预算，证据 `/tmp/s9-sched-v.log`；ADR 中“200µs”笔误已更正。
- `AISEED_TEST_STRICT=1 make test-l3` 已在专用 dockerd（`unix:///tmp/aiseed-e2e.sock`，vfs）整条 EXIT=0（`/tmp/s15-l3.log`：`runtime/docker` 10.6s、`test/l3` 347.9s）；fake-engine 体积口径改为压缩后写出字节，坚持 `<10<<20` 预算（`17c0f230`/`8edfd76e`）。
- api 全包 `-race` 以按首字母六组拆分全部 PASS，0 DATA RACE：`[A-C]` 1005.9s、`[D-F]` 784.9s、`[G-L]` 588.0s、`[M-P]` 886.4s（旧云主机 `s9-race-api-g1..g4.log`）、`[R-S]` 2656.4s（旧云主机 `s9-race-api-g5.log`）、`[T-Z]` 1031.8s（新云主机 `s16-race-g6.log`）。旧云主机 g6 曾因代码同步中间态 `[build failed]`，已在完整工作树复跑通过；auth/store 全包 `-race` 已通过，变更范围定向 `-race` PASS 844.9s。因此 P1-1 关闭（分组覆盖全包，不依赖单一 90m 进程）。

## 10. 后续工作树定向复测

- Linux 新机隔离快照：API 与 Store 定向测试退出码 0，32 条 PASS（含子用例），0 FAIL，0 SKIP。覆盖终端角色、跨租户 Grant、并发硬配额、预留跨 Store 重启与释放、模型文件配额、撤权后禁止扩容。原始 Go JSONL SHA-256 为 `ac4d6fca110b77f5f88375338ae7d063d715c259ea3cdf9b03ee864108115355`。
- Linux 旧机 Chrome：`20261228t124928z-9df12d78` PASS，server 制品 SHA-256 为 `7fe33bbdac1474b94259ad3e6e80f1d7454eac3ec028157dd48696ecfd7895e9`，报告 SHA-256 为 `2e5b0eb974f44a2d4203664e4982582bc9d3b3c32b0e37a189523fc99f932e3c`。本租户容器终端收到 PTY 输出，跨租户终端和 pull-proxy 返回 404；成员锁定后 SSE 与 WebSocket 在 1011.7ms 内关闭，旧会话返回 401。
- Linux 旧机实际 server 进程重启：对已运行部署发出 SIGTERM，使用同一 SQLite 数据目录拉起新进程。同一实例 UUID 仍为运行状态，部署、实例和 GPU 卡的 running 配额计数不变；夹具清理成功，Docker 无残留。报告 SHA-256 为 `1933b76b25195cdec6a3e7e193ad97a055e936e762c49893e7028d5e447b8ee9`，矩阵总状态为 `NOT_COVERED`。
- Linux 旧机评测重启：对同一 SQLite 数据目录执行 SIGKILL 后启动独立 server。原在途评测以 `BENCHMARK_SERVER_RESTARTED` 失败，排队评测以原 ID 恢复并完成。上游收到 2 个请求、完成 1 个；租户评测配额（reserved, running）从 (1, 1) 到 (0, 1)，最终归零。命令退出 0，报告 SHA-256 为 `a7ff94bec198bf6fe4131362b1b83a97f23443ba26675bb28880ab55bbb77dca`。本次只启用评测场景，矩阵总状态仍为 `NOT_COVERED`；没有覆盖 GPU 租约或双租户重启隔离。
- 同一旧机制品扩展评测重启：第二租户独立账号的会员列表仅含自身租户，重启前后查询两条外租户评测均返回 404，评测列表为空，配额（limit, reserved, running）始终为 (1, 0, 0)。脚本退出 0、server 已停止，[报告](benchmark-restart-isolation-report.json) SHA-256 为 `27bc31b895fe16bd9b8d118273f7bcf51ecba90271b9e5c0a7c16dd53684598f`。此轮矩阵只启用评测场景，整体仍为 `NOT_COVERED`。
- 最终门禁首次运行退出 2：`proxy_store_type_files` 为 17/15，`files_over_600` 为 10/8。网关改用现有控制面适配层的租户状态和请求配额接口，部署控制器和模型文件存储各拆分超长文件。新机定向回归 29 项通过（含修正夹具后仅重跑的一项），无跳过；架构检查退出 0，两项分别为 15/15 和 8/8。
- 重跑完整 `make test` 的新机独立快照为 `aiseed-tenant-final.Z7ggnF`，源文件清单 SHA-256 `4e6cf5fb5ce9d783f54156858fe21ca607be8c3dfc56c3361d229ff746e89beb`。最终门禁按本次源码的实际结果登记。
- 上述重跑已通过架构检查，随后被浏览器覆盖登记阻断：`/tenant` 的文案使用 `tenant:navigation`，覆盖清单只读通用命名空间。修正工具从实际导航读取命名空间后，覆盖检查 95/95 通过。下一次完整门禁日志使用 `-r2` 后缀，源清单 SHA-256 `1dd044282ca813c8c933ac9259292b2fd0bf21939ea434dd4795f79a33a77730`；该快照不含后来追加的双租户重启脚本断言。
- `-r2` 的 Go 集成测试发现三个夹具未申请节点操作凭证：维护窗口解除封锁、ZStack 部署删除后的节点清理、ZStack Provider 删除前的节点清理。测试改为通过真实 API 申请凭证，保留原业务断言。新机独立快照 `aiseed-tenant-gate-fixes.eUBsAQ` 三项定向均通过，日志为 `/tmp/aiseed-tenant-gate-fixes.eUBsAQ-node-hooks.log`。
- 新机助手节点诊断和扩展模块的定向 Go 回归：15 PASS（含子用例），无失败或跳过，原始日志 `/tmp/aiseed-tenant-gate-fixes.eUBsAQ-connection-final.jsonl`。控制台节点客户端申请与目标和动作绑定的能力；助手诊断要求填写访问理由，当次凭证只随首个请求发送。节点详情、连接诊断、地址编辑和助手 RTL 共 88 PASS，0 FAIL，0 SKIP（`/tmp/aiseed-tenant-final-rtl.log`）；API 文档及 TypeScript 编译通过。
- 新机生产 server 的 GPU 租约重启用例：`TestCloudGPULeasesConvergeOnServerRestart` PASS、0 SKIP（21.49s），日志 `/tmp/aiseed-tenant-gpu-restart.XG781e-fixture.log`，SHA-256 `c0089357d420d0e2b6414ea4a491246743ec48a37a95d1903c953a81195173d3`。夹具写入两条外部操作中断后的持久状态，用真实二进制和同一 SQLite 重启；待确认预留被确认，已释放硬件对应的配额退回，二次重启无重复查询或写操作。只验证启动恢复与 ZStack HTTP 契约，不覆盖真实 GPU 或在供应商写入过程中杀进程。
- 完整门禁使用不含新增 GPU 重启用例的快照 `aiseed-tenant-final-ui.CNDcpV`，清洁源码清单 SHA-256 `5d920ea1d4d3b23f6c8d1f2d6ace6290dff55a1bd99004db2bef8ab746b341dc`。最近一轮日志 `/tmp/aiseed-tenant-final-ui.CNDcpV-make-test-tsc.log`；新用例有独立的 Linux 运行证据。前两次启动分别止于传输产生的 AppleDouble 文件和无用的 TS import，未进入 Go 全量测试。

## 11. 当前第三、第四步收尾

工作树基线为 `173f01e7e0df10fa9252e53a564f5afbe5eda096`，带未提交差异。以下 Chrome 报告共同验证的 server 制品 SHA-256 为 `9abd890dd226d1629e6471f96e241889d0d9ca376e6dc37225ab60cb370b8b34`；不能以基线 HEAD 代替该制品指纹。各报告分别记录脚本和夹具身份。

| 场景 | Chrome 结果 |
| --- | --- |
| [租户治理与运行时隔离](tenant-switch-final-browser-report.json) | PASS：同名部署、独立身份、跨租户终端拒绝、撤权断开 SSE/WS、审计与观测隔离 |
| [助手切换及独立成员撤权](assistant-member-revocation-browser-report.json) | PASS：旧会话 401，上游流被取消，另一有效会话仍可访问 |
| [助手模型来源](assistant-model-sources-browser-report.json) | PASS：本地 OpenAI 兼容夹具与 AISeed 内部部署间切换；撤销对话能力、停止或删除部署均返回明确 503，原配置仍绑定原部署 |
| [助手内部部署唤醒](assistant-wake-browser-report.json) | PASS：真实 server/agent 与容器内假引擎的休眠/唤醒路径；不验证实际 GPU 内存释放 |
| [助手确认卡](assistant-approval-tenant-browser-report.json) | PASS：切到另一租户后提交返回 409，旧会话返回 401，无业务写入 |
| [MCP 重新鉴权](mcp-tenant-binding-browser-report.json) | PASS：旧令牌只读租户 A，新令牌只读租户 B，撤销后 401，两侧测试模型均删除 |
| 节点诊断弹窗：[英文](assistant-node-diagnostics-en-report.json)、[中文](assistant-node-diagnostics-zh-report.json) | PASS：空白理由不可提交，取消无受限请求，确认后只签发一次目标节点能力并随助手请求转发 |

- 新机当前 `make test` 的源清单 SHA-256 为 `e45f53684d4c920a3aa6eff11068a57f633f8d75bcd2808b1f9c154e2b7a6664`。Go 全量已通过；前端发现节点删除夹具未模拟平台能力申请，追踪链接夹具仍模拟平台遥测配置接口。修复后新机隔离目录 `aiseed-final-ui-fixtures.NcBYrJ/tests.log` 覆盖三个原测试文件，53 PASS、0 FAIL、0 SKIP；全量批次仍以原始退出码为准。
- 旧机严格 L2 首轮退出 2：29 PASS、46 FAIL、4 SKIP；4 项性能用例独立运行。失败集中在旧的注册、诊断夹具未按平台能力契约请求。修复后 7 条实际进程定向通过，原始 JSONL SHA-256 `cd29c02bfcd097094370561df211d00f045b5782b25f88b7abec5d8f9a7f3565`，专用 Docker 无残留。修复后的完整 L2 日志在 `aiseed-final-layers.C3cVo8/evidence/l2.log`。
- 旧机严格 L3 首轮退出 2：528 PASS、1 FAIL、2 SKIP。KV 场景未达调度阶段预期；测试实例设 1 GiB 保留量，仍用真实磁盘检查、真实容器和 2 GiB 目录额度。定向复测 KV 挂载与镜像检查均通过，退出 0、0 SKIP、无残留容器（同目录 `l3-focused.log`）；Quay digest 拉取为独立的外部网络用例，尚未验证。首轮整条 L3 仍记退出 2。
- 旧机[双租户评测重启与审计](benchmark-restart-audit-report.json)退出 0。两个租户的配额审计事件在重启前后逐字相同，双方审计完整性接口均返回 verified；仍是评测单场景，整体矩阵为 `NOT_COVERED`。
- 新机模型复制重启定向 L2 通过（25.95s）。SIGKILL 前读到实际传输进度和 `Reserved=12,582,971`；恢复后物理文件字节一致，预留归零，已用由 `12,582,971` 精确增至 `25,165,942`。日志 `aiseed-copy-quota-restart.iFgtT5/test.jsonl`，SHA-256 `0ffab381f196a6d0cf786c65bcd768249febce39de3825cdf373fd89e23841db`。
- 稳定检查：静态浏览器覆盖检查已通过；新机定向 race、受影响包 vet、200 节点对比和 Batch 检查点真实重启仍按各自实际退出码收证。当前不调整两个 ADR 的实施状态。

### 收尾结果更新

- 完整严格 L2 复测退出 0：75 个顶层用例通过（含子用例共 91 个 PASS 事件）、0 FAIL、4 SKIP，4 项跳过均为单独触发的规模场景。耗时 1212.790s，专用 Docker 无残留。原始日志 `aiseed-final-layers.C3cVo8/evidence/l2.log`，SHA-256 `319281b638fa03e06334f750b506c38c76862810716f73463fac68465436184f`。
- [Batch 重启报告](batch-restart-recovery-report.json)：旧机同一 SQLite 上 SIGKILL 前确认 8 条已经完成，恢复后 32 条唯一结果均成功，running 配额从 1 归零；server 停止且容器无残留。此轮仅启用 Batch，矩阵总值 `NOT_COVERED` 表示其他恢复场景需引用各自的报告。
- 新机定向 race、受影响包 vet 与带 L2 标签的 vet 均退出 0（`aiseed-tenant-final-followup.F6MOUk/evidence/`）。最终工作树的完整 `make test` 退出 0：Go 294 个包通过，前端 4,989 PASS、0 FAIL、0 SKIP。日志 `aiseed-verified-gate.vMBnm6/evidence/make-test.log` 的 SHA-256 为 `c24654f48cbdd72a7dc0ce102f02083aa51c3fe18255cd4acb6f6fc4b05e941e`；对应源清单 `2f8dec675f7de259be1639193e26b1765d09b214ec451c0cc577cd1f60719e34`，与本地产品及测试源码核对通过。
- 完整严格 L3 退出 0：530 个顶层用例通过（含子用例共 947 个 PASS 事件）、0 FAIL、1 SKIP，跳过项为默认关闭的 Quay digest 拉取。同一快照单独启用该网络场景后 1 PASS、0 FAIL、0 SKIP。Z100 与 K100AI 在严格 umask 下均通过，复现并修复的是测试夹具未按生产 helper 设置快照权限的问题；专用 Docker 无残留。原始日志 `aiseed-l3-release.01fnQh/evidence/l3.log` 和 `registry.log`，SHA-256 分别为 `93c7323fcb2e3d80d25df749d2478a9773bebd8cbe7c6545c7c61e05988ffefb` 和 `d6c810643521eb985861ba6ea05cbe84ac9761b5dc9531354dddccd1ee7e58db`。
- 200 节点对比已退出 0，见 [规模报告](fleet-churn-200-report.md)。这轮只验证 200 节点 churn；其余独立规模场景不能据此标记通过。
- 新机按同一清单验证并构建 server，SHA-256 `6947f162a1f2d01344108be62dc6ae4729987c12930b9d691cd573244ee2ee82`。该制品上的助手租户切换（[英文](assistant-switch-release-en-report.json)、[中文](assistant-switch-release-zh-report.json)）和节点诊断弹窗（[英文](assistant-node-diagnostics-release-en-report.json)、[中文](assistant-node-diagnostics-release-zh-report.json)）均为 PASS。故障版只移除空理由时按钮禁用条件；Chrome 在该断言失败，变异检查退出 0，报告 SHA-256 `ff6dd4c090e6b6809aa4be80f3cc3c613960cce7dd98bcab386e3b0b2a5c9d05`。两份制品及原始日志在 `aiseed-final-browser.rcEGVt/evidence/`。

本轮第三步的进程恢复和第四步的最终门禁/200 节点对比已收证。仍需单独验收真实云厂商写入中断、千节点规模及本轮 L2 跳过的其他性能场景。助手使用的第三方来源为协议夹具，未验证真实第三方服务；不能据此将 ADR 的商用验收标为完成。

## 12. 第五步：验收归档与发布判定（2026-12-29）

本节是当前判定入口；上文保留每轮的原始结论。以产品与测试源码清单 `2f8dec675f7de259be1639193e26b1765d09b214ec451c0cc577cd1f60719e34` 及最终浏览器制品 `6947f162a1f2d01344108be62dc6ae4729987c12930b9d691cd573244ee2ee82` 标识最终批次。历史 Chrome 制品 `9abd890d…` 的报告仍可追溯，但不能归为最终制品；保留报告原始的 `status` 与 `missing`。

| 验收项 | 判定与证据边界 |
| --- | --- |
| 默认门禁、race 与 vet | 最终 `make test` 退出 0，Go 294 包、前端 4,989 项通过；最终候选有受影响包定向 race、vet 和带 L2 标签的 vet 证据。旧快照的全 API 分组 race 单列，不当作最终候选的全包 race。 |
| 多进程和容器 | 严格 L2 75 个顶层通过、4 个独立用例跳过；严格 L3 530 个顶层通过，Quay digest 拉取单独启用后通过。原始退出码、日志指纹和清理记录见 §11。 |
| 双租户与撤权 | §11 保留真实 Chrome 请求与清理证据，覆盖同名隔离、终端、SSE/WS、审计和观测；部署、评测、Batch、模型复制和 GPU 租约各有进程恢复证据。供应商写入恢复只验证了协议夹具中的可恢复状态。 |
| 助手与模型来源 | 最终制品中英文切换和节点诊断通过；独立撤权、确认卡、MCP、内外来源、唤醒及部署失效见各自报告。浏览器使用本地兼容 upstream。 |
| 规模 | 200 节点 churn 对比通过；默认 L2 跳过千节点重部署、网关负载、日志规模和服务端评测负载。200 节点报告不替代这四项。 |

**发布判定：ADR 0103 和 ADR 0106 继续保持「实施中」。** 归档完成后，按[剩余清单的下一批验收表](remaining-todo.md#下一批验收2026-12-29)补证。计划只按全新安装验收；匹配版本备份恢复与原地升级是两件事，已有同库进程重启记录不能代替独立恢复演练。

## 13. 第六步：独立恢复、助手敏感值与规模验收（2026-12-29）

- **同版本备份恢复通过。** 旧云主机使用 §12 制品，通过安装器备份并在空目录启动独立 server。两租户的同名模型、配额、审计和助手来源保持，原有两条凭据路由均通过，主 SQLite 完整性检查通过，恢复进程已停止。覆盖主库和经兼容夹具验证的外部助手配置；未覆盖观测库或模型文件。原始报告 `aiseed-step6-backup-retry.OkZ0Nk/backup.json`，SHA-256 `3db34ee95576af02265aca00d6889baed3e958c8d0bb5539ac457898af343b2e`。
- **旧数据库启动门禁通过。** 有版本和无版本的两类历史库均被拒绝，server 各退出 1，数据库与配置未变更；只新增启动日志与锁文件。演练退出 0，原始报告 `aiseed-step6-old-retest.HnSfnr/evidence/legacy/report.json`，SHA-256 `f1bc59f155ab5eada2e4dc7a9d8456acd5778091d1eb99710fd7a56593458d09`。
- **助手敏感值 Chrome 复测通过。** 以配置、候选和流式响应、服务日志及三类浏览器存储检查上游测试凭据与内部访问地址。报告 `aiseed-step6-old-retest.HnSfnr/evidence/browser/report.json`，SHA-256 `aafb51a8bc153841761ced113fd10b7f059edc3a65e82778919032c93c0e5382`；退出 0，专用 Docker 前后清单一致。真实第三方模型仍未验收。
- **规模首轮有两处失败。** 千节点重部署在第 257 个节点暴露了夹具的授权 ID 上限；调整为按已纳管节点的 UUID 授权。网关压测完成 20,694 个请求、请求错误为 0，但查询只返回 0/50 个部署的路由计数；确认查询错误地按物理节点过滤 `node=server` 的部署样本。修复后仍要求所有部署和实例标签通过当前租户校验，未经归属校验的平台样本继续隐藏。两处修复需以独立复测结果结案，不能沿用 §12 的候选版本结论。
- 日志规模首轮同样在第 257 个节点失败，归入同一个授权夹具修复。`TestMetricsQueryScopesServerRoutingCounters` 在修复版源码上通过，覆盖当前租户计数可读、其他租户的部署或实例及平台无归属计数不可读。修复制品 SHA-256 `7ad460850349dd4157adb1cf073f0b0800a9e865cb7c2a8d25e43ef53c7159bc`，构建、定向回归和初始源码上的三文件覆盖清单保留于 `aiseed-step6-scale-retest.tE6DIL/evidence/`。
- **网关规模复测通过。** 50 个部署、400 个实例、1,000 个流式客户端共完成 20,603 个请求，0 错误；全部部署及实例有路由计数，最大副本偏差 7.8%（预算 25%）。退出 0，修复版 `test-fleet-gateway-load-processes.log` 的 SHA-256 `475ac88d70c5287507861aef8857f25974da4b066728e23a5fd6019b6c8a5a3e`。
- **千节点重部署复测通过。** 1,000 节点在线，500 个节点各重部署两轮，1,000 个部署均进入运行，一次掉线重连或心跳过期都未发生。峰值 RSS 1,134.9/2,048 MiB，重部署期间使用 837.3/2,000 CPU 秒，部署列表 p99 为 1.553s。该用例未开启可选的 GPU 库存读采样。退出 0，修复版 `test-fleet-perf-processes.log` 的 SHA-256 `3ded008a4a4c432fb3792f9fa7aa65a1b5eaeee8ab5add3f2664ed4d3ae93180`。
- **服务端评测负载通过。** §12 制品以 300 个并发会话配置完成 5,126 个请求，0 失败，峰值 RSS 778/2,048 MiB。退出 0，首轮 `aiseed-step6-fleet.Eo21y6/evidence/test-fleet-benchmark-processes.log` 的 SHA-256 `17e5deba3c6793013ca04f783ffc1d7f7fe877dd2e74aac398fadd26157386ca`。该场景未使用本次修复的指标查询，保留原始结果。
- **日志规模复测通过。** 1,000 节点、500 个节点重部署两轮，首屏 p95 6ms、关键词查询 p95 41ms、直方图 p95 109ms、新日志可查延迟 p95 926ms。退出 0，修复版 `test-fleet-log-scale-processes.log` 的 SHA-256 `d2c62b7defb5562ab3a6e337b97078d860d48a2ae6d5248eff602f6a3c77a9f4`。四个规模用例各 1 PASS、0 SKIP；核对两份规模测试目录，无残留进程。
- **外部验收依用户决定保留未验收。** 真实第三方模型与真实云厂商写入中断恢复仍需外部资源。协议夹具和恢复状态模拟的结果不替代外部验收。

当批判定：不依赖外部资源的场景已通过。完整 `make test`、严格 L2/L3 和先前浏览器报告对应 §12 制品，后续指标查询修复有本节的定向和规模证据。真实外部模型的后续验收见 §14；真实云厂商写入中断和阶段 8 组合证据继续单列。

## 14. ADR 0106 真实外部模型验收（2026-12-29）

旧云主机独立 server 与 Chrome 使用 §12 制品。真实上游模型 `gpt-6.2-sol` 连通性返回 200，浏览器保存并刷新后仍读取正确来源和模型。租户 A 普通成员发出一次短测试问题，4.35 秒内收到 12 个文本增量和结束事件，无错误。租户 B 切换完成后没有可用助手配置，按 A 的配置 ID 检查可用性和修改均返回 404。

三份 Chrome 会话的 localStorage、sessionStorage 和 IndexedDB，以及本轮响应与服务日志均未发现明文测试 Key。测试集成已删除、隔离 server 已停止、测试数据已清理。退出 0，见[脱敏报告](assistant-live-external-browser-report.json)，SHA-256 `9cda04c7b12118fca418282cdd77dd5460b04f2a007c3b32091e0874fab035f6`。证据仅覆盖该上游和模型的文本流式对话，不代表其他模型或供应商均通过。

## 15. ADR 0103 / 0106 首期最终候选回归（2026-12-29）

两台 Linux 主机核验同一份 11,202 项源码清单，SHA-256 `2bb889b0290644432377353b4f447d0d9bfc3a438c6a096a86eccb507a29317d`。本节只记录该快照的执行结果。原始首轮退出码和定向补测退出码分别保存；下表的通过数按顶层用例去重。

| 验收 | 结果 |
|---|---|
| `make test`、相关 race 与 vet | 整仓退出 0；前端 4,989 项通过、0 失败、0 跳过；定向 race 92 项通过，普通和 L2/L3 标签 vet 均退出 0。源码快照缺少 Git 比较基准，`make test` 内的 change-record 检查明确跳过。 |
| 严格 L2 | 新机首轮 74 通过、4 跳过、1 失败。磁盘写满用例因宿主拒绝临时挂载，未执行产品断言；在旧机同版源码单独补测通过。合计 75 通过、4 个独立规模用例跳过，原始失败退出码保留。 |
| 严格 L3 | 首轮 527 通过、2 跳过、2 失败。终端隔离改用指向同一专用 daemon 的测试 socket 路径，wrapper 用例复用仓库支持的 Python 3.12 基础镜像；两项定向复测通过。另补过 Docker 镜像检查。合计 530 通过、1 个显式联网的 Quay digest 用例未在本快照执行。 |
| 双租户 Chrome | 资源隔离 `20261229t104518z-ba84724c` 与助手 `20261229t104634z-380701c8`、队列和容器清理检查均退出 0。覆盖同名资源、跨租户访问拒绝、撤权后的受控排空及显式恢复、SSE/WS 关闭、助手草稿与会话、流式切换及成员撤权。报告中的覆盖边界继续有效：助手使用 OpenAI 兼容夹具，资源运行时使用 fake engine，不证明真实 GPU 推理。 |
| 200 节点 churn | 同一负载的基线与候选各通过一次，各 200 次部署进入 `running`；CPU 31.0→36.1 秒，RSS 346.3→307.4 MiB，部署列表 p99 63→113 毫秒。单轮比较不能排除延迟退化。L2 跳过的四项规模用例另见 §13 的版本和报告。 |

两份浏览器报告 SHA-256 分别为 `355c5903bfd06434b43e505b5a465f7c9908af31144f8a1e1afa9482883d0ed6`、`bd9a8534d0fa7868643646192d5127c480793402cbba5f50b32fe885c56d0828`。同一快照构建的 server 和 agent SHA-256 分别为 `173dc6e30d0af6ea213d6f39b24770d6732cda8d470b1dc492f8a6f87d9c497b`、`5edaf18c122d26ae38a5ceabbc898af3c41485cbd620f5c0cb336504c9f83f2f`。专用 Docker 容器清单为空。

本轮首期提交范围不包含 ADR 0107 草案及其索引和交叉引用。提交后应在有真实比较基准的检出中验证 change-record 门禁，再推送。真实第三方模型的先前证据见 §14；真实云厂商写入中断继续暂缓。以上结果用于提交前复核，不改变 ADR 的生产验收状态。
