# ADR-0103 首期剩余待办（按优先级）

生成时间：2026-12-28 07:15 CST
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
| P0-4 | 配额硬上限：200 节点 + 并发 HTTP 压测 | 仅 S4 store 层并发 reservation、写入失败回滚测试 | 脚本用 N 并发 HTTP 请求打同一 quota 维度，断言接受数=上限、拒绝返回稳定错误码、usage 不超发；200 节点 churn 留报告 |
| P0-5 | 重启恢复：真实 server 重启中的任务矩阵 | 仅 store/API 单测；e2e 脚本只有 cleanup 退出 | 真实 server 进程在部署/评测/租约 `reserved` 状态时被 kill 重启：任务状态可收敛、reservation 保留/晋级/释放正确、不跨租户泄漏 |
| P0-6 | 审计与导出（浏览器级） | S6 store/API 测试齐（分页/隔离/篡改/保留/锚点）；浏览器未点导出与清理 | 浏览器登录租户管理员触发导出、下载文件校验 digest；改 `retention_days` 并触发清理后旧事件消失、验证仍可过 |
| P0-7 | 观测隔离（浏览器级） | 仅单测（SSE/日志按租户过滤） | 浏览器在租户 A 查指标与日志，只返回 A 的实例数据；查 B 实例返回 404；node/agent/server 日志被拒 |
| P0-8 | 助手侧遗漏项（report `missing` 列出） | 独立成员撤权、确认卡拒绝、MCP 重新鉴权、内部推理与第三方服务未覆盖 | 在 `--case assistant` 或新 case 中逐项补断言并写入 report |

> P0-1~P0-7 对应 README §8 的 7 个“部分”格；建议扩展 `test/e2e/tenant_switch_boundary.py`，一脚本输出多 evidence 层，便于复跑与留证。

---

## P1 — 门禁与证据完整性（不改代码也需闭环）

| # | 待办 | 现状 | 完成标准 / 做法 |
|---|---|---|---|
| P1-1 | api 全包 `-race` | 本机 40m、云主机 40m 与 90m 三次包级超时（0 DATA RACE、0 `--- FAIL`，90m 停在 `TestApplySlurmClusterErrorsAreCoded/permission`） | 在云主机把 `./internal/server/api` 按前缀拆成 3–5 组（如 `-run '^TestA-M'` 等）分别 `-race -timeout 40m`，全部 PASS 即视为全包 race 通过；仍超时的组单独记录 |
| P1-2 | 完整 `go test ./...`（Linux 全量） | 本轮只跑定向包 + UI 四片 + L2 三片 + L3；未全量重跑 | 云主机按 `scripts/go_package_shard.sh 1/3..3/3` 分片 `-count=1 -timeout 30m` 跑完，记录失败包（预期既有 darwin 项不出现） |
| P1-3 | `AISEED_TEST_STRICT=1 make test-l3` 整条 EXIT=0 | 仅 `internal/agent/runtime/docker` 的 `TestDockerTerminalSessionsRemainIsolatedOnClose` 因默认 daemon 门槛失败；独立 dockerd 单跑 PASS 2.12s | 不改测试：起专用 dockerd（`--host=unix:///tmp/aiseed-e2e.sock`，vfs）后以 `DOCKER_HOST=unix:///tmp/aiseed-e2e.sock AISEED_TEST_STRICT=1 make test-l3` 整条跑，EXIT=0，跑完停掉并清理 |
| P1-4 | `TestSchedulingActivityAtFleetScale` 200µs p95 复核 | 本机高负载下多次 209–396µs；云主机空闲未单跑 | 云主机空闲时 `go test -count=5 -run '^TestSchedulingActivityAtFleetScale$' ./internal/server/api`，记录 p95；若仍超预算，单独立 issue，不靠放宽预算 |
| P1-5 | ADR 旧快照段清理 | 已在 12-28 验收节标注历史快照，并改写当前验收阻塞为真实结果；ADR 状态仍保持「实施中」 | 后续若 ADR 内容继续变化，以 2026-12-28 验收 README §8/§9 及更新证据为准，勿据旧快照翻转状态 |

---

## P2 — 待确认的开放项（需给结论，不一定是缺陷）

| # | 待办 | 现状 | 完成标准 |
|---|---|---|---|
| P2-1 | controller 中 platform maintenance 与 deployment-owned worker 的读取审计：image acquisition、cache cleanup、instance lifecycle、sleep/wake、failover 的撤权语义 | 仅出现在 ADR 行 47（12-25 段落），12-28 段落未明确关闭或确认 | 逐项核对代码与测试，在 ADR 写明“已关闭（证据）/仍开放（计划）”；若开放则补负例测试 |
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
