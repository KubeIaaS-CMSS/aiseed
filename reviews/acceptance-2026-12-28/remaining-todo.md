# ADR-0103 首期剩余待办（按优先级）

生成时间：2026-12-28 07:15 CST；状态更新：2026-12-28 11:20 CST
依据：`docs/adr/0103-tenant-identity-and-resource-governance.md`（2026-12-28 节、旧快照段）与 `reviews/acceptance-2026-12-28/README.md` §8/§9
目标：让 ADR-0103 状态可从「实施中」改为「已实施（阶段 8 证据齐全）」。

---

## P0 — 阶段 8 矩阵未覆盖格（ADR 改状态的直接阻塞）

来源：ADR 行 733；README §8 行 93–102、§9 行 106；两份 e2e report 的 `missing` 字段。

| # | 待办 | 现状 / 缺口 | 完成标准 |
|---|---|---|---|
| P0-1 | 同名隔离：deployment / benchmark / storage | e2e 已覆盖模型、AI 配置、API key；这三类只在单测覆盖 | `tenant_switch_boundary.py` 增一层：两租户同名创建这三类资源，各自列表/详情只看到自己的，跨租户按 ID 读取 404；report 新增对应 evidence 层 |
| P0-2 | 跨租户直连：terminal / proxy | 旧 cookie 拒绝、API 负例已有；terminal/proxy 未在浏览器覆盖 | 浏览器会话 A 租户拿 B 租户实例 UUID：terminal WebSocket 握手被拒、proxy 请求 404/403，写进 report |
| P0-3 | 撤权即时生效：SSE / WS 浏览器级 | 仅单测（session 撤销、`provider_testconn_revocation_test.go`、tenant route matrix） | 浏览器保持 SSE `/events` 与一条长连接，另端撤销 membership/角色后，5s 内连接关闭/后续消息不再到达，并留截图或日志证据 |
| P0-4 | 配额硬上限：200 节点 + 并发 HTTP 压测（**HTTP 部分已闭环 `8590e499`；200 节点 churn 未完成**） | S4 store 层并发 reservation/回滚 + `TestTenantQuotaHardLimitUnderConcurrentHTTPRequests`（12 并发 / limit=3，接受 3、拒绝 9 且均为 409 `QUOTA_EXCEEDED`，usage 与落库不超发） | 补 200 节点 churn 报告 |
| P0-5 | 重启恢复：真实 server 重启中的任务矩阵 | 仅 store/API 单测；e2e 脚本只有 cleanup 退出 | 真实 server 进程在部署/评测/租约 `reserved` 状态时被 kill 重启：任务状态可收敛、reservation 保留/晋级/释放正确、不跨租户泄漏 |
| P0-6 | 审计与导出（浏览器级）**已闭环 `b072f3bf`** | e2e `audit-export` 层：6 页 12 条、digest、integrity、retention 更新并恢复，PASS | 已完成，见 `tenant-switch-boundary-report.json` |
| P0-7 | 观测隔离（浏览器级）**已闭环 `b072f3bf`** | e2e `observability-isolation` 层：平台日志 403、他租户实例日志 404、指标 200 且为空，PASS | 已完成，见 `tenant-switch-boundary-report.json` |
| P0-8 | 助手侧遗漏项（report `missing` 列出） | 独立成员撤权、确认卡拒绝、MCP 重新鉴权、内部推理与第三方服务未覆盖 | 在 `--case assistant` 或新 case 中逐项补断言并写入 report |

> P0-1~P0-7 对应 README §8 的 7 个“部分”格；建议扩展 `test/e2e/tenant_switch_boundary.py`，一脚本输出多 evidence 层，便于复跑与留证。

---

## P1 — 门禁与证据完整性（不改代码也需闭环）

| # | 待办 | 现状 | 完成标准 / 做法 |
|---|---|---|---|
| P1-1 | api 全包 `-race` **已闭环** | 六组按首字母拆分全部 PASS、0 DATA RACE：`[A-C]`1005.9s / `[D-F]`784.9s / `[G-L]`588.0s / `[M-P]`886.4s / `[R-S]`2656.4s / `[T-Z]`1031.8s（`s9-race-api-g1..g5.log`、`s16-race-g6.log`） | 已完成 |
| P1-2 | 完整 `go test ./...`（Linux 全量）**已闭环** | 新云主机三片全绿：`s16-fullgo-1.log`、`s17-fullgo-2.log`、`s17-fullgo-3.log` 均 EXIT=0；合并后回归修复见 `ce58baa8` | 已完成 |
| P1-3 | `AISEED_TEST_STRICT=1 make test-l3` 整条 EXIT=0 **已闭环** | 专用 dockerd 整条 EXIT=0（`/tmp/s15-l3.log`，347.9s），fake-engine 体积口径修复 `17c0f230`/`8edfd76e` | 已完成 |
| P1-4 | `TestSchedulingActivityAtFleetScale` p95 复核 **已闭环** | `/tmp/s9-sched-v.log`：缓存 p95 1.10–4.08ms（预算 200ms）、非缓存 77–101ms（预算 2s）；ADR “200µs” 笔误已更正 | 已完成 |
| P1-5 | ADR 旧快照段清理 | 已在 12-28 验收节标注历史快照，并改写当前验收阻塞为真实结果；ADR 状态仍保持「实施中」 | 后续若 ADR 内容继续变化，以 2026-12-28 验收 README §8/§9 及更新证据为准，勿据旧快照翻转状态 |

---

## P2 — 待确认的开放项（需给结论，不一定是缺陷）

| # | 待办 | 现状 | 完成标准 |
|---|---|---|---|
| P2-1 | controller 中 platform maintenance 与 deployment-owned worker 的读取审计 **已关闭 `223f6c50`** | 有 `dep.TenantID` 时均走 `ForTenant`；残留全局读限于 `TenantID==0` 兼容与平台级节点缓存清理 | 已在 ADR 记录结论 |
| P2-2 | ADR 状态与 frontmatter | `status: "实施中（首期尚未完成验收）"`；行 12 同 | P0 全过 + P1-1~P1-3 闭环后，改状态为已实施并更新日期与阶段 8 矩阵 |
| P2-3 | 验收证据目录收尾 | e2e 脚本改动后两份 report 需重生成并归档到 `reviews/acceptance-2026-12-28/`；README 补最终数字 | 新 report 的 `source_sha` 与最后代码提交一致；README 未覆盖格清零 |
| P2-4 | 架构预算 slack 收紧（可选） | `check_architecture.sh` EXIT=0 但有 11 条 slack warnings（如 `api_store_import_files` 171/172、`api_goroutines` 4/5） | 逐条处理或保留 warning 并在 ADR 记录原因 |
| P2-5 | 云主机卫生（可选） | 工作副本停在 `2bb9da21`（`276540e1` 仅文档未同步）；`~/aiseed-tenant-review-20261225-p0-1` 等旧副本与 `/tmp/s8-*.log` 占磁盘；当前剩余 18G | 同步 `276540e1`；删旧副本与 `/tmp/s8-*` 日志（保留 `~/aiseed-evidence*/`）；确认无残留 dockerd/测试进程 |

---

## 建议执行顺序

1. **P0-1~P0-8**：扩 e2e，逐层补证据（最大工作量，决定 ADR 何时改状态）。
2. **P1-1、P1-2**：云主机分片跑完 api `-race` 与 Linux 全量 `go test`（可与 P0 并行）。
3. **P1-3、P1-4**：`DOCKER_HOST` 指向专用 dockerd 整条跑 L3；空闲单跑规模性能用例。
4. **P1-5、P2-1**：统一 ADR 口径，给 worker 读取审计一个明确结论。
5. **P2-2~P2-5**：状态翻转、证据归档、可选清理。

## 完成判定（可改「已实施」的条件）

- 阶段 8 矩阵 8 格全部“通过”（含浏览器/端到端证据），不再有“部分”。
- api 全包 `-race`、Linux 全量 `go test ./...`、`make test-l3` 整条均为 EXIT=0。
- `TestSchedulingActivityAtFleetScale` 有明确结论（通过，或单独立 issue 且 ADR 注明豁免理由）。
- ADR 旧快照段不再与现状矛盾。
