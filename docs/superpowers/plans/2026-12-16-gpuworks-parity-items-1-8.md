# GPUWorks 对齐项目第 1–8 项收尾实施计划

> **交给后续智能体：** 按任务逐项执行并更新复选框。工作树可能包含其他未提交改动；开始前先检查并保留它们。只有用户明确确认后才进入第 9 项。

**目标：** 完成并可审查地验收此前从 gpuworks 选出的第 1–8 项功能，将每项的实现证据、剩余边界和运行结果准确记录在对应 ADR。

**方法：** 以 ADR 0095–0102 为每项唯一决策来源。先核对当前分支与已有验收证据，再按功能域补缺口；功能验证通过后跑完整仓库门禁、Linux/L2/L3 和规模回归。硬件不可用时保留“未验证”状态，不以 fixture 或上游定义替代真机证据。

**技术栈：** Go 静态二进制（CGO_ENABLED=0）、SQLite、React/TypeScript、Playwright/Python、Docker 独立 daemon、Linux L2/L3 与显式 L4 真机环境。

---

## 接手规则与当前基线

本计划覆盖第 1–8 项：

1. [ADR 0095：容器资源限制与宿主访问边界](../../adr/0095-container-resources-and-host-access.md)
2. [ADR 0096：镜像版本能力](../../adr/0096-image-version-capabilities.md)
3. [ADR 0097：评测冲突队列](../../adr/0097-benchmark-conflict-queue.md)
4. [ADR 0098：节点升级、连接地址与四层入口](../../adr/0098-node-upgrades-and-connection-operations.md)
5. [ADR 0099：存储重新挂载与模型目录操作](../../adr/0099-storage-remount-and-model-operations.md)
6. [ADR 0100：部署路由与网关协作](../../adr/0100-deployment-routes-and-gateway-cooperation.md)
7. [ADR 0101：AI 助手受控修改](../../adr/0101-assistant-controlled-changes.md)
8. [ADR 0102：新增加速卡厂商](../../adr/0102-additional-accelerator-families.md)

第 9 项租户、账号与资源治理由 [ADR 0103](../../adr/0103-tenant-identity-and-resource-governance.md) 单独管理；本计划不授权实施它，也不应为 1–8 顺手增加租户字段、SSO、角色系统或配额。

ADR 记录截至 2026-12-15/16 的开发进展：针对性 Go/UI/浏览器证据已有不少；ADR 0095 的资源限制容器 cgroup 与中英文浏览器链路、ADR 0097 的中英文队列浏览器主线、ADR 0098 的管理地址浏览器链路、ADR 0101 的助手部署 Docker 主线已有具体报告。整体 `make test`、Linux L2、vet 和 tagged compile 在近期记录中通过过，但不同提交快照的结果不能自动证明当前 HEAD 通过。ADR 0099 的 Linux 完整 Make 已含相关 store 回归；仍有新版 L2、规模与浏览器矩阵待做。ADR 0100 的既有共享网关性能数据没有每请求 CPU 硬门禁，且没有覆盖其新增路由的浏览器主线。ADR 0102 的真实 GPU/runtime/推理能力仍受硬件证据限制。

上述是“接手时检查的线索”，不是本轮执行结果。后续执行者须对当前检出重新验证，不能把复制过来的历史 PASS 当成本次 PASS。每次验收报告至少记录：提交 SHA、命令、退出码、PASS/FAIL/SKIP 数、测试环境、报告/日志位置、清理结果和未覆盖项。私有地址、凭据、token、机器序列号等放 `secrets/`，公开文档只引用脱敏后的证据标识。

## 文件与责任边界

- `docs/adr/0095-*.md` 至 `docs/adr/0102-*.md`：各功能的决策、实施状态、验收矩阵和最终证据；只更新对应项，不把未实现写成已实现。
- `test/e2e/coverage/*.json` 与各 `test/e2e/*browser*.py`：浏览器用例范围、真实请求/持久化/agent/runtime 证据和负例；登记当前覆盖边界，不存历史 PASS。
- `test/e2e/*.mk`、`Makefile`：已有多步或被 CI 调用的 E2E 入口。只在确需新多步流程或 CI 入口时新增 target；单用例直接记录完整命令。
- `internal/server/**`、`internal/agent/**`、`internal/accelerator/**`：按 ADR 已定的包边界修正产品代码。变更前从 ADR 的实际实现说明和 `rg` 结果定位现存文件，不依据文件名猜实现。
- `docs/dev/testing.md`、`docs/reference/`、`docs/how-to/`、`docs/reference/support-matrix.md`：只更新对用户可见的当前行为、验收入口和确实已支持的矩阵。
- `docs/adr/README.md`：只在状态发生变化时同步 ADR 索引。

## 阶段 0：接手快照与范围冻结

**目的：** 防止其他未提交功能被覆盖，并确认哪份代码对应现有证据。

**检查文件：** `git status --short`、`git diff --stat`、`git diff -- docs/adr/0095-*.md ... docs/adr/0102-*.md`、八份 ADR、`docs/dev/testing.md`、`test/e2e/browser-e2e-testing-standard.md`、`CLAUDE.md`、`CONTEXT.md`。

- [ ] 记录当前分支名、HEAD SHA 和工作树状态；不要 `reset`、checkout 覆盖文件或清除他人的改动。
- [ ] 逐份读取 ADR 0095–0102 的决策、实施说明、未完成复选框和最近验证时间，形成每项“实现 / 定向验证 / E2E / 全仓门禁 / 环境外验证”状态表。
- [ ] 对照 `git diff` 确认 ADR 中叙述的实现确实存在于当前代码；若 ADR 是先于代码写的，先修正状态说明，不要开始外部验收。
- [ ] 查阅 `secrets/test-environments.md` 获取现有远端测试环境与专用 Docker daemon 配置。不能把聊天中曾出现的 IP/密码复制进本计划、shell 历史、测试日志或公开文档。
- [ ] 运行 `git diff --check` 和 `make check-doc-links` 建立基线。基线已有失败时保存原输出，区分既有失败与本计划引入的问题。

**完成门槛：** 得到按提交 SHA 绑定的基线表；8 项每一个未完成项都能指向具体 ADR 条目或验收证据缺口。

## 阶段 1：第 1 项——容器资源限制与宿主访问

**决策依据：** ADR 0095。当前已记录资源解析、旧值迁移、真实 Docker cgroup 限制和现有部署编辑浏览器主线；仍须按 ADR 补齐表单场景和整体验证。

**主要代码区域：** `internal/server/deployment/container_resources.go`、`internal/server/deployment/host_access.go`、`internal/server/api/dto/container_resources.go`、`internal/server/api/deployments*`、`internal/server/planning/`、`internal/agent/runtime/`、`internal/server/store/`、`ui/src/` 的部署/模板/站点资源表单与实例详情。

- [ ] 先跑 ADR 指向的资源解析、迁移回滚、部署创建/评估/编辑/克隆、agent CLI 和 Pod fixture 测试；用失败定位产品缺陷，不重写已通过的规则。
- [ ] 覆盖浏览器的部署新建、模板继承、站点默认按卡、明确不限、取消零写、仅保存不改正在运行容器、重启后当前/下次差异。中英文按 browser 标准真实执行。
- [ ] 覆盖默认拒绝的特权模式、宿主 namespace、capability、设备、危险目录挂载和设备环境变量；管理员显式放行仍应显示风险项；平台设备注入与选卡值不得被用户值覆盖。
- [ ] 使用独立 Docker daemon 执行 `make test-l3`，并执行 ADR 0095 的资源用例（可复用 `python3 test/e2e/deployment_replicas.py --case resources --locale en|zh`）。检查容器内 cgroup2 的 `cpu.max`、`memory.max`、`memory.swap.max`，只核对本次创建且有 run-id 标签的资源。
- [ ] 将 UI 完整组件矩阵与 `test/e2e/coverage/` 登记项对齐；RTL 使用可访问角色/文本，覆盖 loading/empty/error/success 与键盘操作。浏览器必须验证真实 API、独立 GET、刷新和运行时证据。
- [ ] 评估真实 GPU 是否是当前具体用例的必要条件；合成 GPU 仅证明调度链路，不能写成 GPU 推理通过。

**针对性验证：** 按当前文件中的测试名运行相关 Go 包；`go test -race -timeout 40m` 覆盖实际改动的 server/store/planning/agent/runtime 包。前端执行对应 RTL、`npm run build` 与 i18n 检查。

**完成门槛：** ADR 0095 中仍适用的 E2E、race、架构与运行时清单有逐项结果；没实际运行的环境/引擎组合明确留作未验收。

## 阶段 2：第 2 项——镜像版本能力事实

**决策依据：** ADR 0096。能力必须来自同一镜像构建的目录事实，由统一启动解析消费；未知保持未知，上游结论不能扩大本地支持声明。

**主要代码区域：** `build/runner-images/matrix.yaml`、`cmd/aiseed-image-manifest/`、`internal/server/imagecatalog/`、`internal/server/inferencecatalog/`、`internal/server/deployment/`、`internal/server/planning/`、模板导出与支持矩阵生成器。

- [ ] 运行矩阵生成器的确定性、tag grammar、manifest 签名/哈希、旧版 projection 和升级覆盖测试；执行 `make image-manifest` 的校验路径与 `make check-architecture`。
- [ ] 用同一引擎版本、不同构建的正反例验 KV 内存/磁盘层、HMA 关闭、最低内核和 dGPU 限额；验证外部 KV 后端不会错误套用原生 KV 限制。
- [ ] 验证未知、支持、不支持三态分别在预览、创建、启动和 controller 重建中保持一致；用户显式选择的镜像不得被静默替换。
- [ ] 对旧目录做导入、投影重算与完整目录防覆盖回归；升级失败应保留原数据与 marker，修正后可重复迁移。
- [ ] 依据 ADR 中记录的证据来源逐个查看镜像构建证据。如果没有对应本地硬件，不新增“已验证”支持条目；上游定义与离线 fixture 分别标注为来源与解析测试。
- [ ] 若该项改变模板展示，运行相关 UI 与真实 API 浏览器用例，核对导入/导出精确 JSON 以及中英文能力说明。

**完成门槛：** 目录/生成/签名/启动消费链闭合；同版本不同构建的反例有效；本地未复验的硬件限制在 ADR 与支持矩阵中保留为限制。

## 阶段 3：第 3 项——评测冲突持久化队列

**决策依据：** ADR 0097 与 `docs/dev/benchmark-reporting-standard.md`。队列等待不得混入发压时长、吞吐或有效样本分母。

**主要代码区域：** `internal/server/benchmark*`、`internal/server/store/entities_benchmark.go` 和 benchmark migration/queue 文件、`internal/server/api/benchmark*`、benchmark DTO、`ui/src/pages` 评测页面、`test/e2e/benchmark_queue_browser.py`、`test/e2e/coverage/benchmark-conflict-queue.json`。

- [ ] 先阅读评测报告规范，并核实 ADR 记载的 `admitted_at` 迁移：schema、版本 marker、重复迁移、事务中途失败回滚、旧行未知值和修复输入后重跑。
- [ ] 运行公平队列矩阵：同一目标冲突、不同目标并发、较早等待者阻止越过、取消、超时、目标消失、凭据失效、暂时读取失败、server 重启与重复认领。
- [ ] 对并发创建与 claim 做竞争/事务测试；证明一个候选只被准入一次，且取消后没有残留任务或后台发压。
- [ ] 用 `make test-e2e-benchmark-queue` 分别完成中英文浏览器主线；至少证明冲突拒绝零写、取消弹窗零写、排队持久化、刷新回读、取消等待项、阻塞者完成后准入。独立统计每项实际发压请求和报告分母，检查等待时长不计入测量窗口。
- [ ] 追加 ADR 当前缺口：节点发压入口、多阻塞者公平性、server 重启/到期恢复、失效凭据与暂时错误、用户可见错误码/默认值/本地化。
- [ ] 跑 `go test -race -timeout 40m` 覆盖队列/store/API/执行器；检查 server 发压带来的 CPU/RSS，执行第 10 阶段的 200 节点 churn 比较。

**完成门槛：** 报告中的 planned/observed/inferred 数值清楚；每一种终态有稳定 code；无重放未知已发压任务；定向浏览器与存储恢复测试各自提供独立证据。

## 阶段 4：第 4 项——节点运维入口

**决策依据：** ADR 0098，分升级排空、连接地址、PROXY protocol 三条链路分别关单。

**主要代码区域：** `internal/server/hub/agent_upgrade*`、`internal/server/controller/` 的升级调和、`internal/server/api/` 节点升级与地址路由、`internal/server/proxyproto/`、`internal/server/serverconfig/`、`internal/server/recovery/`、节点管理 UI、`test/l2/`。

- [ ] **升级排空：** 补真实浏览器→server→真实 agent→独立容器链路。证明批次并发上限、关联部署节点避让、升级前摘除网关新请求、在途请求 drain、未知结果占名额、两个未知后暂停派发、取消/agent 重连/制品不可用恢复和重试。
- [ ] 在独立 server 重启和 agent 断线/重连场景中核对数据库状态与真实运行版本；客户端返回“成功”不够，必须读取 agent 版本或实际二进制/容器行为。
- [ ] **地址与 SSH 恢复：** 当前管理地址浏览器证据已覆盖保存/观测分离和真实 agent 重连；补充使用新保存地址的远端 SSH 恢复。地址必须从 `secrets/test-environments.md` 读取，绝不写入测试报告明文。
- [ ] **PROXY protocol：** 保留已有 TCP fixture，增加/运行真实 HAProxy 容器到原生 TLS listener 的 E2E。可信源必须匹配才接受 v1/v2 头；非可信来源头、可信来源无头、慢/截断头应拒绝或在界定时限内结束；验证真实客户端 IP 进入访问日志/限流，同时 X-Forwarded-For 不能覆盖它。
- [ ] 检查 routes 变更后更新 `internal/server/api/router_inventory_test.go`，覆盖鉴权、成功、校验、404/405 与错误响应；UI 覆盖 en/zh 和键盘。
- [ ] 执行 L2 的断线、server 重启、升级生命周期，以及 L3 的 HAProxy/真实容器路径；容器环境没有在线 agent 共用同一 Docker daemon。

**完成门槛：** 升级、SSH 恢复、TCP 代理三条各有独立真实证据；其中一条通过不得替代其他两条。

## 阶段 5：第 5 项——存储与模型目录生命周期

**决策依据：** ADR 0099。此项规模最大，按持久化生命周期边界拆成 5A–5E；每一子项独立测试和关单。

**主要代码区域：** `internal/server/store/` 的 storage/model-file/deletion 生命周期文件与迁移、`internal/server/modelmeta/`、`internal/server/deployment/`、`internal/server/controller/directory_deletion.go`、`internal/agent/app/storages*` 与目录删除 owner、`internal/server/api/storages.go`/`model_directory_*`/`related_deletion.go`/`resource_batch.go`、`ui/src/pages/StoragePage.tsx` 与模型/部署列表、`test/e2e/storage_remount_browser.py`、`test/e2e/model_directory_browser.py`、批量/关联删除浏览器入口。

### 5A：重新挂载

- [ ] 验证站点资格、显式节点集、活跃实例/下载/传输时拒绝、16 并发和 4 分钟 deadline、取消不再派发。
- [ ] 在 Linux 临时挂载环境完成真实试挂成功、试挂失败保留原挂载、卸载后新挂载失败时恢复、agent/server 重启后的 ownership/gate 恢复。
- [ ] 验证门禁同时覆盖模型上传/下载及实例非模型共享目录；不能只验证 UI 禁用。

### 5B：目录发现、登记、导入和删除

- [ ] 执行 `python3 test/e2e/model_directory_browser.py --locale en` 和 `python3 test/e2e/model_directory_browser.py --locale zh`；核对独立 API、SQLite、页面刷新、真实 agent 文件内容散列。
- [ ] 覆盖完整模型、多个模型、上级目录、空目录、部分下载、发现未知、读取失败、force、预览后变化；读取失败、识别失败和模型格式错误必须区分。
- [ ] 对远端删除意图验证 server 关闭/重启、controller 重建、agent 断线/重启、RPC timeout/错误/身份不匹配、重复操作 ID、原目录隔离与后来同路径新目录。执行节点离线时不可切到没有回执的另一个节点。
- [ ] 核对共享副本后来加入的新节点/缓存不会被漏保护；保留文件回执只清理登记，不误删保留内容。

### 5C：模型和部署批量动作

- [ ] 分别执行 `python3 test/e2e/model_batch_browser.py --locale en` 和 `python3 test/e2e/model_batch_browser.py --locale zh`，验证筛选解析成固定 ID 快照、重复/超 100 整体拒绝零写、并发逐项失败、预览后新增资源不被误选、刷新回读。
- [ ] 分别执行 `python3 test/e2e/deployment_replicas.py --case batch --locale en` 和 `python3 test/e2e/deployment_replicas.py --case batch --locale zh`，验证 start/stop、rolling/all restart、delete 的真实容器和网关状态；每个批次响应逐项核对，取消后不派发后续项。
- [ ] 错误、无权限和部分成功时检查 UI 逐项结果，不允许前端并发循环替代 server 批量接口。

### 5D：关联删除与部署写入竞态

- [ ] 运行模型与节点关联删除浏览器用例；运行实例（含 stopped/removing 记录）必须阻止删除；只对用户明确勾选的部署 ID 操作，force 不绕过实例门禁。
- [ ] 节点删除须 SSH 卸载前预检、卸载后再核验；任一数据库删除失败需事务回滚且不发删除事件、不清授权缓存。
- [ ] 运行共享/本地模型目录删除与普通/多机/PD 部署并发的竞争测试，证明文件快照、读预留、事务内复核一致；新加入适用节点和缓存应加入保护范围。
- [ ] 覆盖未知远端结果撤回、精确回执重试、关闭/重开数据库、controller/agent 重建和中途错误恢复。

### 5E：目录关注与观测

- [ ] 验证 Dashboard 八组计数与目标列表共享 server 谓词；`null` 表示未知，禁止前端扫描全部模型或逐存储请求详情。
- [ ] 验证有界缓存失效、查询数固定、200 节点/大量目录时 RSS/CPU 不随每行全量重扫增长。
- [ ] 所有 API/DTO 用精确 wire JSON；所有新路由更新 route inventory；错误使用稳定 code/参数并有 en/zh 文案。

**第 5 项验收命令：** 按具体用例运行受影响的 store、modelmeta、deployment、controller、agent/app、API Go 包；Linux 上 `go test -race -timeout 40m`。随后 `make test-integration`、相关真实浏览器、`make test-l2`、独立 Docker 下 `make test-l3`。Store 在 macOS 曾有 WAL 文件组身份环境失败记录；Linux 通过不能改写为该 macOS 问题已修复，需在同一平台复现后分辨环境与代码。

**完成门槛：** 5A–5E 每条决策都有行为测试；任何恢复测试都证明资源不误删、路径不误用、事件不重复；数据库迁移满足 marker/幂等/回滚规约；fleet 门禁通过。

## 阶段 6：第 6 项——部署路由、调用能力和繁忙协作

**决策依据：** ADR 0100。既有共享 `/v1` 网关压测不覆盖新声明路由、`/serve` 专属地址与忙时拒绝。

**主要代码区域：** `internal/server/proxy/`（路由表、serve address、custom route、忙时准入）、模板/目录 schema 与投影、`internal/server/api/` 部署/模板 handler 与 route inventory、`internal/server/deployment/`、部署详情/模板页/Playground UI、`test/e2e/deployment_replicas.py` 与新增的路由专属浏览器场景。

- [ ] 测试模板 routes 导入/导出和旧模板读时兼容；精确路由优先于最长前缀；重复、含糊转义、路径穿越、非法通配符、`/*` 和 `/v1/*` 均拒绝。
- [ ] 真实浏览器端到端验证 `/serve/<正确转义服务名>/...` 与共享 `/v1` 的声明路由：方法、路径、请求头/body、非 JSON 请求和响应字节、流式响应、错误、超时、取消、负载均衡和副本内重试。
- [ ] 验证接管后的新旧服务名、API key deployment scope、同名部署隔离、平台自有 models/key/files/batches、404/405。自带路由不能绕过令牌授权，也不能暴露引擎任意管理接口。
- [ ] 验证 `GET /v1/key` 只给当前令牌授权范围内模型与能力，不泄漏 key、其他部署或秘密字段。
- [ ] 忙时检查覆盖容量全已知、部分未知、PD/多机、唤醒/排空、优先级、分词请求、生成请求、内部探针、重试、取消与连接关闭；选择副本与占运行位必须原子，拒绝不得留下使用量/耗时记录。
- [ ] 配置网关 CPU 与 RSS 的实际硬门槛。使用 `make test-fleet-gateway-load-processes` 比较固定基线和候选，记录请求成功数、错误、吞吐、TTFT/E2E、server CPU-seconds、每请求 CPU、峰值 RSS 和副本分布；每请求 CPU 门槛不得空缺，不能仅报告 RSS 后称规模预算通过。
- [ ] 更新 ADR 0100 与文档/API reference；运行 `make api-docs` 生成派生 API 文档，路由 inventory 覆盖所有新路由。执行 `go test -race -timeout 40m` 覆盖 proxy 与并发准入。

**完成门槛：** 新增路由与 busy behavior 各有真实浏览器、独立持久化/授权证据；网关负载门禁达到仓库 1000 节点/3000 实例目标，CPU 与 RSS 预算有可执行阈值。

## 阶段 7：第 7 项——助手受控修改闭环

**决策依据：** ADR 0101。现有助手部署 Docker 主线已证明确认后的真实 agent 行为；自然过期、跨身份、未知结果恢复和完整路由分类仍须按 ADR 核实。

**主要代码区域：** `internal/server/aihelper/` 操作分类/change session/pending changes、`internal/server/api/ai_changes.go` 与路由影响清单、平台令牌鉴权、`ui/src/assistant/`、`ui/src/assistant/AssistantChanges.tsx`、`test/e2e/assistant_changes_browser.py`、`test/e2e/deployment_replicas.py --case assistant`、coverage inventory。

- [ ] 对所有管理 API 路由核对分类完整性：读/预演、可恢复修改、不可恢复修改、禁止助手执行。新增路由缺分类时 CI 必须失败；密钥、插件、安全/出口配置、SSH、升级等禁止动作不因 HTTP 方法或模型输出而放行。
- [ ] 验证四档模式、控制台默认确认、API 默认只读、调用方原有权限不扩张、MCP 默认只读；平台 token 旧 `read`/`write` 保持授权语义，新 reversible/all-write 不越权。
- [ ] 对真实业务入口证明确认前零 I/O/零写；确认卡固定方法、路由、影响等级和请求 body；确认时重新授权和复核目标；卡片一次消费、重复提交 409、会话过期拒绝、最多 5 动作、失败停止后续动作。
- [ ] 使用 browser 验证自然 5 分钟确认卡到期，等待期间身份注销/换用户后的跨身份拒绝；用独立会话/API GET 检查数据和页面状态，不以模型答复作为成功证据。自然过期测试等待真实 TTL；若测试注入时钟，同时保留真实 TTL 的集成验证。
- [ ] 注入业务已执行但响应丢失/线程切换/server 重启等未知结果，确认系统显示未知且不自动重放；恢复旧存档中的运行中动作也不得重新执行。
- [ ] fixture 自检要拒绝错误协议、工具注入扩权、秘密字段、越界路由和不完整 SSE；错误 fixture 不能落成 PASS。验证敏感请求/错误没有进入审计日志。
- [ ] 中英文 RTL 和浏览器覆盖 loading/empty/error/success、键盘确认/忽略、取消、过期、部分失败；部署启停/扩缩要有真实 agent、容器与网关证据。
- [ ] 跑 `go test -race -timeout 40m` 覆盖 aihelper/API/pending state；完整门禁阶段再次执行 Make/L2/L3。

**完成门槛：** 所有路由分类封闭；授权、确认、过期、未知结果和实际执行都有正负例，且助手从未能把模型输出当作权限。

## 阶段 8：第 8 项——新增加速卡厂商的支持边界

**决策依据：** ADR 0102、[加速卡厂商接入规范](../../dev/add-accelerator-vendor.md)和 ADR 0082。先完成与当前代码声明范围一致的离线验证；真机能力逐组合开放。

**主要代码区域：** `internal/accelerator/`、`internal/agent/gpu/`、`internal/agent/gpu/testdata/additional-vendors-provenance.md` 与厂商 fixtures、`internal/server/hardwarecatalog/`、支持矩阵/字典/图标与 vendor E2E 报告。

- [ ] 按接入规范逐条评审 Iluvatar、Moore Threads、MetaX 定义：PCI 身份、命令版本/参数/默认值/错误格式、部分和空输出、权限/超时、设备序号稳定性、指标单位与可用能力；任何未声明能力继续视为不支持。
- [ ] 运行三家各自 parser/selector/prober/metrics/view 测试、全量 vendor 自洽测试、指标注册、架构守护、race、`CGO_ENABLED=0` server/agent 构建与 tagged compile。
- [ ] 用真实工具输出更新原始 fixture provenance；不得只根据文档或注释调整解析器。验证 nvidia-smi 兼容工具不会抢占原厂选择，PCI identity 变化时拒绝映射到错误卡。
- [ ] 当前 ADR 明确三家 runtime 未开放时，真实验证目标是 server 在调度前拒绝、agent 对授予返回 `ACCELERATOR_RUNTIME_UNSUPPORTED`；不把拒绝能力误写成已可部署。
- [ ] 如要开放某个 runtime，先由具备该硬件的人提供该精确组合（机器/卡型号、驱动与用户态版本、容器运行时版本、镜像 digest、命令/日志）的证据；分别验证非 0 卡、非连续卡、未授予卡不可见、真实引擎启动、真实对话。sleep/wake、PD、PP 各自独立验收，不可从单卡聊天外推。
- [ ] 每个组合通过后才修改对应 vendor 定义、准确 wire JSON、生成矩阵、公开支持矩阵、图标和 en/zh 文案；失败或缺少机器时保持关闭并记入 ADR 的未执行项。

**完成门槛：** 三家识别与监控声明有源数据、fixture 和离线测试；工作负载能力保持逐组合证据门槛，不可用假 GPU/通用 Docker fixture 替代真机验收。

## 阶段 9：当前提交的集成验证

八项定向实现和各自单项验收完成后，执行本阶段。任何新代码修复都需要重跑其相关定向测试以及之后受影响的门禁。

- [ ] `make test`：完整 UI 构建/i18n/架构/文档/Go 单测门禁；保存原始 stdout/stderr 和退出码。
- [ ] `make test-l2`：Linux 实际完整运行，不接受 compile-only 代替；关注测试端口名额和失败现场。
- [ ] `make test-l3`：在 Docker daemon 可用的隔离 Linux 环境运行；同时检查 `go test -tags=docker -v ./test/l3/ | grep -c '^--- SKIP'`，记录每个 skip 并将关键容器 case 以 strict 模式执行。退出码 0 但全部容器测试 `t.Skip` 不算通过。
- [ ] `make check-tagged-build`：确认带标签 suite 编译通过；编译通过不等同于运行 L2/L3。
- [ ] `make vet` 与所有实际改动 Go 包的 `go test -race -timeout 40m`；如果整个 server 大包超时，不能将超时算成功或失败，按包与资源条件继续完成。
- [ ] `make check-architecture`、`make check-doc-links`、`make check-change-record`、`make check-artifacts`（仓库当前 target 可用时）、`make api-docs` 后确认生成文件干净、`make image-manifest`/对应验证器、`git diff --check`。
- [ ] `AISEED_FLEET_NODES=200 make test-fleet-perf-processes`：目标自身设置 `AISEED_TEST_PERF=1`；运行前提供 `AISEED_FLEET_SERVER_BIN`、`AISEED_FLEET_HOST_BIN` 和隔离工作目录，以固定基线与候选二进制串行对比节点 churn。记录 server CPU-seconds、RSS、成功部署数、心跳/掉线与接口延迟。性能结果不得通过删除断言或放宽预算来“修绿”。
- [ ] `make test-fleet-gateway-load-processes`：验证网关每请求 CPU 与 RSS 硬预算；如目标用于版本比较，锁定基线 SHA 与候选 SHA。
- [ ] scoped 清理各 E2E run-id 创建的 agent、节点、部署、模型记录、SSH 转发、容器、镜像和临时目录；绝不执行未限定到本次 run 的全账号/全 daemon 清理。保留失败现场直到日志与资源状态已收集。

**完成门槛：** 所有命令按当前 SHA 有可核对结果；跳过与未执行明示；所有测试自有资源清零；无新增预算豁免、测试绕过或架构上限放宽。

## 阶段 10：写回状态并交付

- [ ] 对照 ADR 0095–0102 将每项验收复选框更新为已完成/未执行；不要把“机器不可用”改写成通过，也不要为方便整体关单而放宽 ADR 的支持边界。
- [ ] 更新每份 ADR 的实施验证记录：提交 SHA、精确命令、运行环境、报告路径/证据 ID、跳过/未执行项目、性能数据与资源清理结果。避免重复复制冗长日志，长期证据留在测试 artifact 或私有 `secrets/`。
- [ ] 仅当对应全部验收范围完成时更新 ADR frontmatter 的 status 和 `docs/adr/README.md`；部分完成继续标“待验收/部分实施”。
- [ ] 更新 `docs/dev/testing.md` 中实际可用的 E2E 命令/环境前提；更新 `docs/reference/support-matrix.md` 只纳入证据通过的厂商和镜像组合；运行 `make api-docs` 而非手改派生 API 文档。
- [ ] 检查文档将“当前能力”“限制”“待验收”分开表述，所有内链有效，公开文档不引用私有 `artifacts/` 或写入云地址/凭据。
- [ ] 最终运行 `make check-doc-links`、`make check-change-record`、`git diff --check`，查看完整 `git diff --stat` 与逐份 ADR diff，确保更改只属于规划授权范围和本轮实际验收。

**交付标准：** 接手者能从每项 ADR/本计划定位代码、测试、真实浏览器入口和运行环境；每条已支持能力都能追溯到实际证据；剩余未验证项有准确原因与重新执行条件。
