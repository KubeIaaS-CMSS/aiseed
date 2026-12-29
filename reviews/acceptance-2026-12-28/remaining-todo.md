# ADR-0103 首期剩余待办（按优先级）

生成时间：2026-12-28 07:15 CST；状态更新：2026-12-29 CST
依据：ADR 0103、ADR 0106 与[验收记录](README.md) §11–12。先看下表；后续 P0/P1/P2 保留分批来历和证据。
目标：让 ADR-0103 状态可从「实施中」改为「已实施（阶段 8 证据齐全）」。

---

## 下一批验收（2026-12-29）

| 优先级 | 待验收 | 通过标准 |
|---|---|---|
| 1 | 匹配版本备份恢复与安装边界 | 主库独立恢复、两租户状态对照及两类旧库拒绝均已通过，见 README §13；观测库和模型文件不在本轮备份证据范围内。 |
| 2 | ADR 0106 敏感值与真实外部模型 | 兼容夹具与真实外部模型 `gpt-6.2-sol` 的检查均已通过，见 README §13–14。 |
| 3 | 独立规模门禁 | 千节点重部署、网关负载、日志规模及服务端评测负载均已通过；版本、退出码和指标见 README §13。 |
| 4 | 真实云厂商写入中断 | 依用户决定保留未验收。后续需在可回收的隔离资源上中断真实供应商写入，对照供应商及本地状态，验证无重放、无泄漏及 reservation 正确收敛。 |

最终候选的完整门禁及覆盖场景不重复执行。将各项补证回填到对应 ADR，逐格核对当前制品、组合隔离证据和外部阻塞后，再决定是否修改状态。

## P0 — 阶段 8 矩阵未覆盖格（ADR 改状态的直接阻塞）

来源：ADR 行 733；README §8 行 93–102、§9 行 106；两份 e2e report 的 `missing` 字段。

| # | 待办 | 现状 / 缺口 | 完成标准 |
|---|---|---|---|
| P0-1 | 同名隔离：deployment / benchmark / storage **已闭环（阶段 1）** | e2e `same-name-runtime-resources` 层：两租户同名部署（ID 1/2、真实实例 UUID 各异）与同名评测（ID 1/2）隔离；存储同名平台唯一 409、按租户授权隔离；列表/详情只见自身、跨租户按 ID 404 | 已完成，见 `tenant-switch-boundary-report.json` |
| P0-2 | 跨租户直连：terminal / proxy **已闭环（阶段 1）** | e2e `terminal-and-proxy-direct-access` 层：A 租户浏览器会话拿 B 租户节点/实例 ref，terminal WebSocket 未打开且准入 404（与不存在 UUID 一致）、pull-proxy 404；授权侧 pull-proxy 200、terminal WS 101 打开 | 已完成，见 `tenant-switch-boundary-report.json` |
| P0-3 | 撤权即时生效：SSE / WS 浏览器级 **已闭环（阶段 1）** | e2e `stream-revocation` 层：独立 operator 浏览器保持 SSE `/events` 与容器 terminal WebSocket，另端锁定 membership 后两条连接 **892.8ms** 内均关闭（预算 5s）、无后续消息、会话 401 | 已完成，见 `tenant-switch-boundary-report.json` |
| P0-4 | 配额硬上限：200 节点 + 并发 HTTP 压测（**HTTP 与 200 节点 churn 已完成阶段二验证**） | S4 store 层并发 reservation/回滚 + `TestTenantQuotaHardLimitUnderConcurrentHTTPRequests`（12 并发 / limit=3，接受 3、拒绝 9 且均为 409 `QUOTA_EXCEEDED`，usage 与落库不超发）；阶段 2 正式 200 节点/100 churn/2 rounds PASS：200 deployments 均 running、掉线重连 0、heartbeat stale 0、GET /deployments p99=97ms、quiesced 62ms、DB +2.6MiB、server 峰值 RSS 386MiB/预算 2048MiB、churn CPU 36.2s/预算 600s，见 `fleet-churn-200-report.md` | 已完成阶段二验证；最终阶段仍需将报告纳入最终验收并确认其它配额余项 |
| P0-5 | 重启恢复：真实 server 重启中的任务矩阵 | 旧机已验证部署配额保持、在途及排队评测收敛、双租户审计连续性和隔离；Batch 在 SIGKILL 前完成 8 条，恢复后 32 条均唯一成功且运行配额归零。新机验证模型复制配额只结算一次，以及 GPU 租约待确认预留、释放、再次重启幂等。见 README §10–11。 | GPU 租约证据覆盖真实 server 启动与 ZStack HTTP 夹具；供应商实际写入中途断开仍未验证。 |
| P0-6 | 审计与导出（浏览器级）**已闭环 `b072f3bf`** | e2e `audit-export` 层：6 页 12 条、digest、integrity、retention 更新并恢复，PASS | 已完成，见 `tenant-switch-boundary-report.json` |
| P0-7 | 观测隔离（浏览器级）**已闭环 `b072f3bf`** | e2e `observability-isolation` 层：平台日志 403、他租户实例日志 404、指标 200 且为空，PASS | 已完成，见 `tenant-switch-boundary-report.json` |
| P0-8 | 助手租户与模型来源 | 独立成员撤权、确认卡拒绝、MCP 重新鉴权、来源切换、内部唤醒、撤销对话能力、停止及删除部署和节点诊断弹窗已通过 Chrome；最终工作树的 `make test` 及最终制品的中英文助手切换与节点诊断也已通过。见 README §11。 | 本地 upstream 夹具结果不计入第三方在线服务验证；按 ADR 0106 继续区分浏览器级证据与 API 层证据。 |

ADR 0106 中的名称变更需区分两类：现行编辑接口锁定部署显示名称，不能通过该接口改名；现有 `TestAIInferenceServiceBindingAfterServedNameTakeover` 覆盖支持的 served name 接管，验证原配置不会转指另一个部署。模型来源浏览器用例另检查候选与配置响应不含凭据、内部地址或端口；日志、浏览器存储及真实第三方服务应各自引用对应证据。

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
| P2-3 | 验收证据目录收尾 | [验收记录](README.md) §11–12 已归档和标识最终版本报告，并区分历史制品及剩余覆盖。 | 每条新增证据引用实际源码清单和制品指纹；有未提交代码时不能仅以 `source_sha` 的 HEAD 定位，未覆盖项继续保留。 |
| P2-4 | 架构预算 slack 收紧（可选） | `check_architecture.sh` EXIT=0 但有 11 条 slack warnings（如 `api_store_import_files` 171/172、`api_goroutines` 4/5） | 逐条处理或保留 warning 并在 ADR 记录原因 |
| P2-5 | 云主机卫生 | 旧机专用 Docker 在 L2/L3 与 Batch 重启后均无残留容器；已归档可公开结果，保留对应源码、私有日志与常用依赖。 | 按各次运行目录复核未被引用的临时文件；不删除共用 Victoria、镜像、缓存、运行中的源码或其他服务。 |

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
