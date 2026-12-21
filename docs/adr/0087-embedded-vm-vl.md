---
title: "随包内置 VM/VL 与控制面拥有的进程生命周期"
status: "已实施，退出修复已通过真实安装升级验证，待整体验收"
created: 2026-12-03
updated: 2026-12-14
decision: "退出先中断 VM/VL 写入退避，保持存储与 spool 可用，等待 HTTP 和后台生产者及队列排空后再关闭存储、停止子进程；Linux 每个子进程由保留至 Wait 完成的启动线程设置父线程死亡 SIGKILL。"
rejected: "等待生产者后才取消重试会阻塞退出；提前关闭 spool 会丢失最终批次；仅杀 supervisor 无法回收孙进程；不保留启动线程的父线程死亡信号会误杀健康子进程。"
---

# ADR 0087: 随包内置 VM/VL 为本地子进程，保留期可在控制台配置

日期：2026-12-03 · 状态：已接受（已实施）
关联：消解 [ADR 0085](0085-metrics-victoriametrics-only.md)（VM 是指标唯一存储）与 [ADR 0086](0086-logs-store-victorialogs-and-ui.md)（VL 是日志唯一存储）把"网络依赖"交给部署文档与用户的代价——单机形态不再要求用户自备 VM/VL 实例；与 [ADR 0083](0083-ha-via-external-store-and-leases.md) 阶段 1 的观测外置方向一致（观测存储仍是独立进程，只是由 server 自己拉起）；设置热切换沿用 [ADR 0084](0084-metrics-sidecar-forward-to-victoriametrics.md)（已退役）的 settings 三件套骨架与 `outbound.SafeTransport`；保留期配置落在 [ADR 0055](0055-long-term-statistics.md) 的 `DataRetention` 设置行里。

## 背景

ADR 0085/0086 确立了 VM/VL 是唯一观测存储，单机部署也需要一个 VM 和一个 VL 实例。当前落地形态是"用户自备"：用户在 server 同机或另一台机器上 `docker run` 一个 VM 容器、在 `server.yaml` 或设置页里填端点。这对试用、演示和单机生产部署是一道门槛——要理解 VM/VL 参数、要管理容器或 systemd 服务、要在网络层打通。

同时，VM 和 VL 的 `-retentionPeriod` 是启动参数，运行时不能改。当前 `DataRetention` 设置里的 `MetricsHours`/`LogsHours` 已是 no-op（`tsdbvm.Retain`/`logsvl.Retain` 返回 nil，保留期实际由 VM/VL 自己管），但用户在控制台改不了 VM/VL 的保留期——除非手动重启 VM/VL 进程。

二进制文件已就位：`victoria/vm/` 下有 `victoria-metrics-prod-amd64` 和 `-arm64`（各约 27 MB，VM v1.157.0），`victoria/vl/` 下有 `victoria-logs-prod-amd64` 和 `-arm64`（各约 23.5 MB，VL v1.55.0），共约 99 MB，均为静态链接 ELF（当前为 linux 产物）。目录结构与命名不随平台变化：其他平台的产物按同一约定放入同一目录即可。

## 决策

**1. 两阶段启动：先判定模式，再拉起子进程。**

- 阶段 A（纯判定，零副作用）：`resolveMetricsEndpoint` / `resolveLogsEndpoint` 只读配置，返回 `(endpoint, headers, mode)`，`mode` 取四种值：
  - `stored`——settings 保存的端点（用户在设置页填的外部 VM/VL）；
  - `config`——`server.yaml` 的 `metrics_victoriametrics_url` / `logs_victorialogs_url`；
  - `local` / `unset`——两处都空，交给阶段 B 决定本地子进程。
- 阶段 B（仅有必要时执行）：`mode` 为 `local`/`unset` 时，在 `DataDir/victoria-bin/` 找二进制（`victoria-metrics`、`victoria-logs`，名称不含平台后缀），起进程、探健康、取实际端口，`endpoint = http://127.0.0.1:<port>`。二进制不存在 → 启动失败，并明示"配置端点或放入本地二进制"。
- **绝不在 `stored`/`config` 模式下拉起本地子进程**。配了外部端点还拉本地 VM 会白占端口与内存，并与 `DataDir/victoria-data/vm` 的目录锁冲突（第二个进程会直接起不来）。
- 启动顺序（`app.New`）：打开 store → 判定 `mode` → 必要时起子进程 → 构造 `tsdbvm`/`logsvl` → 注入 obsingest。两个子进程中任一个失败，先停掉已起的另一个，再返回错误。
- 数据目录：`DataDir/victoria-data/vm/` 存 VM 的 TSDB 文件，`DataDir/victoria-data/vl/` 存 VL 的数据文件。
- 子进程 stdout/stderr 写入 server 日志（`source=victoriametrics` / `source=victorialogs`）。

**2. 端口由子进程自己证明可用，不做预绑探测。**

- 默认 VM 19428、VL 19429（可经 `server.yaml` 的 `victoriametrics_port` / `victorialogs_port` 覆盖），只绑 `127.0.0.1`，不对外暴露。
- 不采用"先试绑再释放"（父子进程之间有 TOCTOU 窗口，探测通过不代表子进程能绑上）。改为：起进程后 3s 内 `/health` 不通、且 stderr 出现 `address already in use` → 换下一个端口重试，最多 10 个（19428–19437）；实际端口写日志并经 API 回显给设置页。
- 十个端口全失败 → 启动失败并给出可执行的下一步（换端口 / 停掉占用进程）。

**3. 启动期 fail-fast，运行期不退出 server。**

- 启动时本地 VM/VL 起不来 → 明确失败，不做"半死"启动。0085/0086 已定唯一存储，没有降级形态；半死的监控页、日志页比一条错误更难排查。
- 运行期子进程退出 → 指数退避重启（1s/2s/4s…上限 30s），期间写入走已有 spool；**不因观测存储故障退出 server**，正在服务的推理请求不受影响。

**4. 保留期可在控制台配置，保存后重启子进程生效。**

`DataRetention` 设置行新增两个字段：

- `VMRetentionDays int json:"vm_retention_days"`（范围 1–365，默认 30）
- `VLRetentionDays int json:"vl_retention_days"`（范围 1–365，默认 30）

默认 30 天与监控 API 的 `monitorWindowMax`（30 天，`api/monitor.go`）同源：两处各写各的就会漂移，此前 72h 截断 bug 正是这么来的。这两个值改动时同改。

**落字段必须三处同步**，缺一处就表现为"保存成功、永远不生效"：`store.DataRetention` 结构体、`store.DataRetentionLimits` 范围表、`DataRetention.Validate()` 白名单（外加 `DefaultDataRetention` 的默认值）。漏了范围表会因缺键取到 `{0,0}`，让校验对任何非零值必失败，而 `Store.DataRetention()` 在校验失败时静默回落 fallback——日志里一个字都不会留。

`MetricsHours`/`LogsHours` 保留不动（legacy no-op，不影响新字段）。

热生效流程：

- 用户在设置页改 `vm_retention_days`（或 `vl_retention_days`）→ PUT `/api/v1/data-retention`；
- 唯一写路径 `opsstats.ApplyDataRetention` 比对旧值，发现变化 → 调 `victoriaproc.Manager.Restart()`（先 Stop，用新 `-retentionPeriod` 参数 Start）；
- 等 `/health` 返回 200（最多 10s）；
- 重启期间写入走 spool，数据不丢；
- 设置页显示"已生效"。

`DataRetention` 现有契约是"每个值改完即生效、不需重启"（`store/data_retention.go:12` 注释）。这两个字段是**唯一例外**：注释与设置页文案都要明说"保存后重启观测存储生效"。

**缩短保留期必须二次确认，且文案说清不可逆。** VM/VL 缩短 `-retentionPeriod` 等于在后台合并时真删旧数据，365 天改到 1 天就是一去不回。前端 `shortened()` 的缩短确认目前把 metrics/logs 排除在外（上一轮改 readOnly 时加的），恢复可编辑时必须反向纳入这两个新字段。

`opsstats.retain` 里的 `o.obs.TSDB().Retain(...)` 和 `o.obs.Logs().Retain(...)` 调用删除——保留期完全由 VM/VL 进程参数管理，server 不再调用 Retain。

**5. 停机：先排空，再停子进程。**

顺序：停止接收新工作 → `tsdbvm.StopRetries()` 与 `logsvl.StopRetries()` 中断写入退避 → 等待已接受的 HTTP 请求、agent 会话与后台生产者 → 最终请求记账 → 排空指标与日志队列 → 关闭观测存储 → `Manager.Stop()`（各子进程 SIGTERM，10s 未退则 SIGKILL）→ 关闭主库。

取消退避不关闭 HTTP 客户端或 spool：最终批次仍尝试投递一次，暂时失败则持久化到原有缓冲，健康端点仍正常接收。不能等生产者结束才取消重试，因为请求与 server 自身日志生产者也可能正在写入观测存储；不能提前关闭 spool，否则最终批次无法保存。先停 VM 再排空，只会让本该落盘的数据无谓地进 spool，下次启动还要重放一遍。

Linux 的 VM/VL 子进程设置父线程死亡 `SIGKILL`，并由单独的锁定 OS 线程启动且保持到 `Wait` 完成。Linux 的该信号绑定创建线程，不是抽象的 Go goroutine；普通调用线程退役不得结束健康子进程。serve 被直接 SIGKILL 或被已超时的 supervisor 连带结束时，内核终止两个子进程并释放端口与目录锁。此路径不承诺优雅刷新；正常停止仍遵循上述排空与 SIGTERM 顺序。其他平台保留普通启动与显式停止路径。

2026-12-14 验证：离线 HTTP 回归先复现日志最终写入与请求指标写入的退出阻塞，修复后验证及时退出、健康端点最终投递、磁盘缓冲内容与日志重放；Linux 进程 fixture 先复现父进程 SIGKILL 后的残留，修复后验证正常停止、强制结束、启动调用线程退出不误杀，以及相同端口/目录锁的立即重开。相关 app、logsvl、victoriaproc race 与 vet 通过。真实 Linux 随包 VM/VL 的旧配置迁移、安装登录升级、磁盘满、流重连及配置保持等 7 个代表 L2 用例均通过，无跳过。另以实际安装记录 supervisor、serve、VM、VL 四个 PID，验证登录后正常停止（约 6.5 秒）、重启后强制结束 supervisor、原目录再次重启并登录后停止，四进程均回收且无锁残留。升级失败回滚、完整 Make/L2/L3 仍待整体验收，不能由这些代表用例推定通过。

**6. 二进制不进 git，清单进 git。**

- `victoria/` 加入 `.gitignore`。当前它 99 MB 处于未跟踪状态（`git status` 显示 `?? victoria/`），一次误提交就会永久留在 `.pack` 里、再也删不掉。例外：`victoria/manifest.txt` 与 `victoria/LICENSE` 被跟踪。
- 仓库只保存 `victoria/manifest.txt`（约 1 KB）与 `victoria/LICENSE`（标准 Apache-2.0 文本）：清单每行 `文件名 sha256 上游 URL`，pin 住 VM `v1.157.0`、VL `v1.55.0` 与四个产物的校验和；LICENSE 随 checkout 即可用，避免打包/安装时"上游许可证本机缺失"。
- `make fetch-victoria`：按 `GOOS/GOARCH` 下载缺失文件 → 校验 SHA256 → 落 `victoria/{vm,vl}/`；幂等（已存在且校验通过则跳过）；`VICTORIA_MIRROR` 指向内网镜像或离线目录时走同一逻辑。`--into DIR` 额外把本机二进制以稳定名装到运行时目录。
- `package_release.sh` 只从 `victoria/` 取，缺文件（含 `LICENSE`）直接报错退出，**不联网、不静默跳过**。
- `make run-server` 前置 `ensure-victoria`：`<data_dir>/victoria-bin/` 下两个二进制都在且可执行则跳过，否则下载并落地。默认 `data/victoria-bin`，可用 `VICTORIA_BIN_DIR` 覆盖。
- 包内附上游 Apache-2.0 的 `LICENSE`，`selfinstall` 与二进制一同落到 `DataDir/victoria-bin/VICTORIA-LICENSE`。安装时二进制重命名去掉平台后缀（`victoria-metrics`、`victoria-logs`），名称不随 arch 变化。
- 安装/升级写 `DataDir/victoria-bin/` 用临时文件 + `rename`：直接覆盖正在运行的 ELF 会 `ETXTBSY`。
- **install 从运行中二进制旁取源**：归档解压在运行目录（`~/aiseed-<版本>-linux-<arch>/`），`installVictoriaBinaries` 先找运行中可执行文件所在目录的 `victoria/`，安装目录作兜底；两处都没有则跳过（dev build，server 退回要求外部端点）。曾只查安装目录，导致安装后 `victoria-bin` 为空、新 server 启动即退出。
- **upgrade 随包升级 VM/VL**：`stageUpgradeBinary` 解包归档时顺带解出 `victoria/` 树（`victoria/vm/*`、`victoria/vl/*`、`victoria/LICENSE`，仅此扁平形状）；`applyAndCheck` 在启服前把本机 arch 的二进制落地到 `victoria-bin/`。升级前的快照包含旧 VM/VL 二进制（可选成员，`bin/victoria/<名>`），升级失败回滚时随二进制/数据库/配置一并还原——不会出现"新 VM 读旧数据后被回滚成旧 VM"或残留新二进制的混合态。归档没有 `victoria/` 树时不触碰已装的 VM/VL。console in-service 升级路径仍只替换主二进制、不更新 VM/VL（无破坏，只是版本不随动）。

## 取舍

1. **内置子进程 vs 要求用户自备 VM/VL（选内置）。** 内置消除了一道运维门槛（理解参数、管容器、配端点），让 0085/0086 的"单机亦依赖外部 VM/VL"从"用户负担"变为"开箱即用"。代价是 server 多管两个子进程的生命周期、包体积增约 27–50 MB。子进程的崩溃恢复由 server 承担，spool 兜底不丢数据。

2. **随包独立分发 vs go:embed（选独立分发）。** 见决策 6。留一条升级路径：如果后续需要"单二进制零依赖"的形态，在同一叶子包加 embed 实现即可，不影响子进程管理逻辑。

3. **重启子进程改保留期 vs 运行时改（选重启）。** `-retentionPeriod` 是启动参数，运行时不可改，因此必须重启。重启期间写入走 spool，10s 内完成（本地进程无网络延迟），对用户无感。代价是**缩短保留期不可逆**：旧数据在下次合并时被真正删除，所以这一条走二次确认（决策 4），而不是当作无副作用的配置调整。

4. **端口固定 vs 自动扫描（选默认固定 + 子进程自证）。** 默认 19428/19429（与现有 docker demo 端口对齐），绑死 loopback；冲突时靠子进程启动失败来发现并换端口，不做预绑探测（决策 2）。不做端口范围配置——单机两个端口够用。

5. **本地子进程 vs 外部 VM/VL 的切换（显式模式，双向可切，但不搬数据）。** 设置页保存 `mode:"local"` 时复用决策 1 的阶段 B（起进程 → 探健康 → 注入新端点）切回本地；显式本地设置优先于 `server.yaml`，重启后仍生效。本地设置保留旧的外部端点与鉴权 header，只用于之后切回外部，运行期不使用它们。保存 `mode:"external"` 时校验并保存外部端点，配置成功后停止本地子进程；不带 `mode` 的旧请求保持外部端点语义，`mode:"config"` 只是 GET 返回的继承显示值，不能作为保存目标。GET 在该模式下返回 `server.yaml` 继承的端点；设置页只提供 `local` / `external` 两个保存选项，并用只读提示说明当前来源与接管效果。**两种模式的数据不迁移**：切到外部后外部 VM 从空开始，`DataDir/victoria-data/vm` 里的历史留在原地（回切后仍在）。设置页切换模式时必须明说，否则用户会以为历史跟着走了。

## 后果

- 新增 `internal/server/victoriaproc` 叶子包：进程管理 + 端口重试 + 健康检查 + 退避重启，只用 `os/exec` 与 stdlib，不引第三方依赖。
- `app.New` 按决策 1 的两阶段顺序接线；`App.Close` 按决策 5 的顺序停机。**顺序本身是契约**，不能为了少改代码把"起进程"挪到解析之前。
- `resolveMetricsEndpoint` / `resolveLogsEndpoint` 返回值增加 `mode`；运行期切换挂在端点保存路径（`metricsForwardService` / logs storage 设置服务）上，显式 `local` 走阶段 B，显式 `external` 成功配置后停本地子进程。设置页只显示模式，不显示内置子进程的 loopback 端点；`config` 显示为继承来源提示，而不是第三个可选项。
- `DataRetention` 新增 `VMRetentionDays`/`VLRetentionDays`，并同步 `DataRetentionLimits`、`Validate()` 白名单、`DefaultDataRetention`；结构体注释里"每个值不需要重启"的契约要为这两个字段加例外说明。
- `opsstats.retain` 删除对 `TSDB().Retain` 和 `Logs().Retain` 的调用（它们已是 no-op，但调用本身会误导运维以为保留期由 server 管）。
- 设置页"数据保留"卡片的 metrics/logs 组从 readOnly 恢复可编辑，字段换成 `vm_retention_days`/`vl_retention_days`；`shortened()` 纳入这两个字段（缩短不可逆，必须二次确认）；文案明说"保存后重启观测存储生效"。
- i18n 新增文案注意两条既有预算：单条超过 120 字符算 `long`（上限 0），超过 40 字符算 `helper`（当前 303/303 用满）——说明性长句要么压进 40 字符，要么复用已有 key。
- 数据目录新增 `victoria-bin/`（VM/VL 二进制与上游 LICENSE）、`victoria-data/vm/`（VM 数据）、`victoria-data/vl/`（VL 数据）。
- `.gitignore` 增加 `victoria/`；仓库新增 `victoria/manifest.txt`；`make fetch-victoria` 成为构建与打包的前置（`make build` 不强制依赖它，`package_release.sh` 强制）。
- `selfinstall` 布局增加 `BinDir`，安装/升级用临时文件 + `rename` 写入，并随包附上游 `LICENSE`/`NOTICE`。
- **单实例假设**：同一个 `DataDir` 只能有一个 server 实例（两个进程会争 VM/VL 的存储目录锁与固定端口）。ADR 0083 的 HA 形态下，每个控制面实例要么有自己的本地 VM/VL 目录，要么改用外部端点——这一点在 0083 实施时必须显式处理，不能默认成立。
- 平台产物可得性由 `manifest.txt` 按平台记录；某平台没有产物就不提供本地模式（事实约束，不是源码里的分支判断）。
- 文档：`docs/how-to/deploy-victoriametrics.md` 增加"本地内置模式"章节；`docs/reference/configuration.md` 增加 `victoriametrics_port` / `victorialogs_port` 与 `make fetch-victoria`；`docs/dev/release.md` 记录二进制来源与校验和要求。

## 实施顺序

1. `victoria/manifest.txt` + `make fetch-victoria` + `.gitignore`（先把产物来源钉住，后续步骤都依赖本地文件就位）
2. `victoriaproc` 包（Start/Stop/Restart/Endpoint + 端口重试 + 健康检查 + 退避重启）+ 单元测试
3. `app.New` / `App.Close` 两阶段接线（判定 → 拉起；排空 → 停止）
4. 端点解析返回 `mode` + 本地回退 + 运行期切换钩子
5. `DataRetention` 三处同步 + 热切换 + 删除 `Retain` 调用
6. UI 数据保留卡片恢复可编辑（含缩短二次确认）+ i18n
7. `selfinstall` `BinDir` + 临时文件写入 + 上游 LICENSE
8. `package_release.sh` 取产物 + 文档 + ADR 状态更新

1–6 为功能核心（可独立验证）；7–8 为分发（可后续补，但 1 必须先行——否则本地找不到二进制，1–6 在干净检出上跑不起来）。
