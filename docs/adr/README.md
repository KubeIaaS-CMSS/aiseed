# 架构决策记录（ADR）

编号按创建时间递增，一经分配不再复用。部分被后续 ADR 取代的记录保留原文，在正文顶部标注取代关系；所述机制已从代码中删除、结论已由后续 ADR 承载的记录移到 `artifacts/archive/`，本索引保留编号并链接到原文，状态记为「已移出」。新增 ADR 取当前最大编号 +1，文件名 `NNNN-<kebab-slug>.md`，首行标题 `# ADR NNNN: <决策>`。

| 编号 | 决策 | 日期 | 状态 |
|---|---|---|---|
| [0001](0001-image-digest-tag-pull-verify-after.md) | 镜像校验采用「tag 拉取 + 事后比对」而非 digest 不可变引用 | 2026-08-22 | 校验部分已全部废止（image ID 三态 2026-08-23 移除，离线包 blob 比对 2026-10-08 随离线导入删除）；ref 强制带 tag 仍有效 |
| [0002](../../artifacts/archive/2026-09-25-retired-adrs/0002-runspec-field-edit-snapshot-store.md) | RunSpec 覆盖采用「字段级编辑体验 + 实例整体快照存储」 | 2026-08-22 | 已移出（RunSpec 已删除，原则见 0020、0022） |
| [0003](0003-benchmark-engine-embedded-no-containers.md) | 压测引擎内置于二进制，不依赖外部工具与容器 | 2026-08-23 | 有效 |
| [0004](0004-empty-revision-default-branch.md) | 空 revision 表示跟随平台默认分支，不回填 main | 2026-08-23 | 有效 |
| [0005](../../artifacts/archive/2026-09-25-retired-adrs/0005-blueprint-entity-and-catalog.md) | 蓝图为一等实体，两级结构（蓝图×档位），manifest 同构分发 | 2026-08-24 | 已移出（被 0007、0009 取代） |
| [0006](0006-out-of-band-recovery-ssh-credentials.md) | 保存加密 SSH 凭证以支持带外恢复 | 2026-08-24 | 有效；认证材料部分由 0035 修订 |
| [0007](../../artifacts/archive/2026-09-25-retired-adrs/0007-inference-template-schema-v2.md) | 推理模板 schema v2：更名、镜像下沉芯片层、参数字典化反解、证据分级 | 2026-08-28 | 已移出（被 0009、0020 取代） |
| [0008](../../artifacts/archive/2026-09-25-retired-adrs/0008-chip-class-catalog-gating.md) | 芯片类与目录约定式量化门控，匹配从点名改为分班 | 2026-08-30 | 已移出（被 0009 取代） |
| [0009](0009-flat-spec-catalog.md) | 扁平档位目录取代五层证据模型 | 2026-09-01 | 有效；args 列的内部拆分见 0020 |
| [0010](0010-executable-inference-catalog-package.md) | 推理目录采用模型同目录的可执行多文件包 | 2026-09-01 | 镜像不可变条款被 0017 取代；ImageDefaults 层被 0031 删除 |
| [0011](0011-inference-spec-source-identity.md) | 同一原始模型的档位按来源隔离身份 | 2026-09-01 | 有效 |
| [0012](0012-public-url-resolution-order.md) | PublicURL 解析优先级 | 2026-08-23 | 被 0025 取代 |
| [0013](0013-image-command-mode.md) | 容器命令拼装按镜像来源分「命令模式」三档 | 2026-08-24 | 三种模式仍有效，manual 为 0020 的唯一例外通道；按镜像来源给默认值已被 0022、0031 取代 |
| [0014](0014-partition-capability-framework.md) | 切分能力 ready 等于容器级探针通过 | 2026-08-25 | 有效 |
| [0015](0015-playground-request-composition.md) | 试验场请求四层组合（协议定义×目录声明×引擎发现×用户覆盖）与专家模式 | 2026-09-05 | 已接受 |
| [0016](../../artifacts/archive/2026-09-25-retired-adrs/0016-model-kinds-operation-input-projection.md) | 模型分类为 operation 与输入模态的投影 | 2026-09-06 | 已移出（kinds 机制已删除） |
| [0017](0017-embedded-catalog-image-tag-only.md) | 内置目录镜像引用改为纯 tag，不再要求 digest 不可变引用 | 2026-09-07 | 已接受 |
| [0018](0018-explicit-deployment-acquisition.md) | 部署来源显式化，服务端只校验不替换用户选择 | 2026-09-07 | 已接受；部署显式获取方式由 0048 取代 |
| [0019](0019-image-catalog-runtime-compatibility.md) | 镜像目录只维护运行时事实，兼容性采用排序告警 | 2026-09-14 | 已接受 |
| [0020](0020-launch-config-single-source.md) | 启动配置单一事实源：一套字典化参数，命令模式是唯一特殊通道 | 2026-09-15 | 已接受；2026-11-02 修订：字典解不出的模板参数透传并告警，不再拒绝导入 |
| [0021](0021-platform-params-copyable-command.md) | 平台参数与引擎参数分离，展示的命令必须复制即用 | 2026-09-16 | 已接受 |
| [0022](0022-template-owned-deployment-launch.md) | 部署启动配置归模板与显式选择，镜像不再提供可编辑默认层 | 2026-09-19 | 已接受；存量兼容与 `launch_contract` 标记被 0031 取代 |
| [0023](0023-inference-routing.md) | 多副本推理网关默认负载均衡，连接级失败重试 | 2026-09-23 | 已接受 |
| [0024](0024-data-lane-no-ctrl-fallback.md) | 数据面 lane 断开时不回退控制面，等待重连或返回可重试 503 | 2026-09-24 | 已接受；取代 `artifacts/archive/2026-09-08-tunnel-bandwidth/plan.md` §3.2 |
| [0025](0025-server-holds-no-external-address.md) | server 不管理自己的对外地址，地址由拿到它的一方给出 | 2026-09-27 | 已接受；取代 0012 |
| [0026](0026-network-module-boundary.md) | 网络决策集中在纯叶子包与一个服务，网络目录经接口注入 | 2026-09-27 | 已接受 |
| [0027](0027-rdma-network-inference.md) | RDMA 网络由推断加节点固定代替选择器，测试工具优先宿主机、其次内置 | 2026-09-28 | 已接受；修订 0030 决策 1 |
| [0028](0028-pd-disaggregated-deployment.md) | PD 分离部署是一个部署加实例角色，两阶段由现有网关编排 | 2026-09-29 | 已接受 |
| [0029](0029-deployments-reconcile-as-units.md) | 每个部署都按 unit 对账：角色 → unit → rank，一套重试、整组失败与排空 | 2026-09-29 | 已接受 |
| [0030](0030-network-objects.md) | 节点网络是可附加的对象，每节点每角色的解析结果按需计算 | 2026-09-25 | 已接受；原编号 0024，与 0024 数据面 lane 撞号，2026-09-30 改为 0030 |
| [0031](0031-image-catalog-carries-no-launch-config.md) | 镜像目录不承载启动配置，所有部署按同一套启动语义解释 | 2026-10-01 | 已接受；取代 0022 存量兼容部分 |
| [0032](0032-typed-columns-json-as-opaque-snapshot.md) | 持久化事实默认用带类型的列，JSON 列只做整体读写的不透明快照 | 2026-10-01 | 已接受 |
| [0033](0033-replica-level-lifecycle.md) | 生命周期操作落到副本：排空状态、默认滚动重启、多个多机副本、睡眠意图在实例上 | 2026-09-30 | 已接受 |
| [0034](0034-model-files-belong-to-storages.md) | 模型文件属于存储，共享存储上的模型文件只记一行 | 2026-10-02 | 已接受；修改 0018 的获取候选 |
| [0035](0035-platform-ssh-key.md) | server 持有一对平台 SSH 密钥，带外恢复优先用它，不再保存节点密码 | 2026-10-03 | 已接受；修改 0006 的认证材料 |
| [0036](0036-callable-command-owned-by-template.md) | callable 的命令行归模板，平台事实以模板变量给出 | 2026-10-08 | 已接受 |
| [0037](0037-playground-html-preview-isolation.md) | 试验场 HTML 预览在不透明源沙箱里运行，网络默认禁止、由管理员开关放开 | 2026-10-08 | 已接受 |
| [0038](0038-template-image-sources.md) | 推理模板声明镜像来源，系统改写规则只作用于系统镜像 | 2026-10-08 | 已接受；补充 0018 的镜像候选来源；决策 5 由 0048 取代 |
| [0039](0039-inference-metric-sources.md) | 推理指标的来源分层，观察配置由 server 唯一解析、运行中原地更新 | 2026-10-10 | 已接受 |
| [0040](0040-signed-multi-source-distribution.md) | 服务端升级与官方目录走签名索引的多源发布通道，官方目录最后一次导入生效 | 2026-10-11 | 已接受 |
| [0041](0041-platform-api-tokens-and-mcp.md) | 平台 API 令牌与 MCP 服务共用一种凭证 | 2026-10-11 | 已接受 |
| [0042](0042-gateway-request-records.md) | 网关为流式请求向 vLLM / SGLang 要 usage 并剥离多出的块，逐请求记录写独立的 ux.db | 2026-10-12 | 已接受；修订推理指标计划 D4 |
| [0043](0043-health-by-probe-not-rules.md) | 服务健康由探测请求判断，监控不再用规则与阈值下结论 | 2026-10-13 | 已接受 |
| [0044](0044-mac-engines-as-host-processes.md) | Mac 节点的引擎以宿主机进程运行，镜像是 darwin 环境包 | 2026-10-14 | 已接受 |
| [0045](0045-expose-connector-service.md) | 公网入口的连接器跑在独立的连接器服务里，不随 server 启停 | 2026-10-14 | 已接受 |
| [0046](0046-gateway-request-traces.md) | 网关为每个请求建立 W3C trace context，trace id 写进请求记录，逐请求记录按 OTLP 导出 | 2026-10-15 | 已接受；决策 3 由 0047 修订 |
| [0047](0047-pd-request-breakdown.md) | PD 请求的 prefill 阶段由网关实测并单列，KV 传输只给聚合统计 | 2026-10-15 | 已接受；修订 0046 决策 3 |
| [0048](0048-pull-settings.md) | 镜像从哪里拉由节点的拉取设置决定，部署不再选来源 | 2026-10-16 | 已接受；取代 0018 的部署显式获取方式与 0038 决策 5 |
| [0049](0049-expose-trusts-same-host-connector.md) | 公网入口启用期间，server 信任来自本机的转发头 | 2026-10-17 | 已接受；补充 0045 |
| [0050](0050-model-pull-sources-and-proxies.md) | 来源规则同时覆盖模型站点，代理按标签配置，凭据按 host 统一 | 2026-10-17 | 已接受；取代 0048「后果」中模型下载规则留待后续的一条 |
| [0051](0051-agent-launch-configuration-file.md) | agent 的启动配置记在 `<state>/aiseed-agent.conf`，所有启动方式都只是 `run --state` | 2026-10-19 | 已接受 |
| [0052](0052-kubernetes-nodes.md) | Kubernetes 是一种节点来源加一种运行时，卡按需向 kubelet 借用 | 2026-10-19 | 已接受 |
| [0053](0053-storage-files.md) | 整个存储可浏览，只有 `files/` 与 `.aiseed/apps/` 可写；上传先落暂存、成功后才回报，下载边打包边传 | 2026-10-21 | 已接受 |
| [0054](0054-usage-report-and-notices.md) | 用户体验改进计划默认加入，日报发往托管日志服务；发布方通知走签名发布通道 | 2026-10-22 | 已接受；修订 0040 补充的开关取舍 |
| [0055](0055-long-term-statistics.md) | 长期统计与原始观测分开存储：一对象一行、在入库路径上累加、增量写入；Token 用量放主库，其余放 stats.db | 2026-10-22 | 已接受 |
| [0056](0056-image-pull-connection-budget.md) | runveil 镜像拉取的连接数由按仓库 host 的预算自适应，慢连接按同伴相对判断 | 2026-10-27 | 已接受 |
| [0057](0057-units-placed-by-writing-the-pick-back.md) | 多机与 PD 的单元由平台自动放置，做法是把挑选结果写回单元 | 2026-10-28 | 已接受；补充 0028、0029 的放置方式 |
| [0058](0058-scheduling-center-acts-through-operator-orders.md) | 调度中心只执行运维事先下达的指令，休眠让出到每实例残留，节点失联重调度按运维改放置的方式进行 | 2026-10-25 | 已接受；补充 0033；决策 1 的“不抢占、不挂起请求”由 0059 修改 |
| [0059](0059-service-levels-and-the-residency-arbiter.md) | 按服务等级共用 GPU：网关挂起请求等唤醒，驻留仲裁按一条让卡规则抢占 | 2026-10-28 | 已接受；修改 0058；2026-10-29 修订：出让策略取代服务等级与闲置休眠，再修订：出让策略是唯一的选择，预设与自动休眠取消；2026-10-29 修订：新部署作为等卡方 |
| [0060](0060-card-health-from-hardware-facts.md) | 卡的健康只由硬件事实判定；事件类错误要有恢复的证据，人工干预优先 | 2026-11-01 | 已接受；补充 0043 |
| [0061](0061-spec-display-names-written-by-hand.md) | 推理档位的显示名由人写在目录里，不再由前端拼出 | 2026-11-02 | 已接受；修改 0009 |
| [0062](0062-template-components-follow-the-primary-storage.md) | 模板组件跟随主模型落到它所在的共享存储 | 2026-11-11 | 已接受；补充 0034 |
| [0063](0063-apply-to-cloud-clusters.md) | 从云账号接入的托管集群，经用户确认后由 server 用现发的短期 kubeconfig 应用接入 manifest，不保存凭据 | 2026-10-22 | 已接受 |
| [0064](0064-telemetry-stream-on-the-data-lane.md) | 指标与日志批次走数据通道上的遥测流（server 宣告能力位才启用），日志在 agent 侧有界缓冲、重连后补发 | 2026-11-13 | 已接受；补充 0024 |
| [0065](0065-official-catalog-read-tolerantly.md) | 官方推理目录包按模型和档位容错读取：读不懂的跳过并报告，已有的记录保持原样；用户自己的导入保持严格 | 2026-11-15 | 已接受；补充 0040、0010 |
| [0066](0066-agent-state-by-owner-and-lifetime.md) | agent 的状态按所有者与生命周期成组，组合根只做接线 | 2026-11-15 | 已接受 |
| [0067](0067-runtime-outcomes-as-codes.md) | 运行期失败与检查结果用码加参数表达（五个检查状态、UPPER_SNAKE 码、外部输出只在边界按文本识别），英文原文只作 fallback | 2026-11-14 | 已接受；推广 API 层的 ProductError |
| [0068](0068-partitions-share-cards-with-foreign-processes-by-memory.md) | 带显存上限的分区按剩余显存与平台外进程共用一张卡（外部进程显存已知、留 5%/至少 4 GiB 余量；agent 在实例上卡后继续上报原有外部进程，按 `partition_safety_protocol` 2 级把关；整卡与会休眠的部署照旧拒绝） | 2026-11-16 | 已接受；补充 0060 |
| [0069](0069-kv-offload-backends.md) | KV 卸载后端是编译进来、按 (引擎, id) 划分的描述行：调用方只选 id，`kv_offload_backend` 是选择键（只在有可选行时发布），vLLM 的 `--kv-transfer-config` 只在一个组装点合成，PD 按 connector 判定 | 2026-11-16 | 已接受；修订 0021 |
| [0070](0070-extension-tiers-and-edition-boundary.md) | 扩展分四层；单独构建的 server 只经 `cli.Options` 与 `app.Host` 组合，不拿 Store；开源代码只说可用性、不按版本名分支；扩展迁移记在 `namespace_migrations`，`server.yaml` 保留 `extensions:` | 2026-11-16 | 已接受；补充 0040、0067；决策 1、10 被 0071 取代 |
| [0071](0071-installable-extensions.md) | 可安装扩展：通用核心 + 签名插件包。免费由代码决定、热路径判断都在核心、插件经继承 fd 上的 `gwx/1` 推送带类型的表；信任链、掉线宽限与 extclock、本地管理员兜底；扩展路由挂在 `/api/v1/x/<名>/` | 2026-11-17 | 已接受；部分取代 0070；路由前缀已实现，插件宿主尚未实现 |
| [0072](0072-app-and-run-lifetimes.md) | App 持有固定存储、reader/sink 与 exporter；每轮 Run 停止并排空，幂等 Close 最终释放；Hub 等待包含未认证握手的连接工作 | 2026-11-18 | 已接受；补充 0055 |
| [0073](0073-personal-inference-keys-and-batch-ownership.md) | 新推理 key 属当前用户；正用户批处理按用户可见，历史零用户按原 key 隔离，采用显式重新发放而不猜归属 | 2026-11-18 | 已接受 |
| [0074](0074-node-connection-state-from-sessions.md) | 节点连接展示来自认证 session；旧 online 未重连显示 connecting，投影不写回调度事实，保留启动恢复宽限 | 2026-11-18 | 已接受 |
| [0075](0075-slurm-allocates-node-cards.md) | Slurm 计算节点上卡归 Slurm，实例启动前用占位作业借卡，借到哪张用哪张、server 事后改绑；集群以条目接入，健康检查在每个节点引导 agent | 2026-11-15 | 已接受；补充 0052 |
| [0076](0076-rank-scoped-weights.md) | 按 rank 拆分的权重：spec 权重来源的 `subfolder` 写 `${AISEED_NODE_RANK}`，创建时解析成每个 rank 一个模型制品（rank 0 即部署模型，其余绑定记入快照），下载、挂载、磁盘准入都按 rank | 2026-11-19 | 已接受 |
| [0077](0077-template-managed-writable-dirs.md) | 托管的可写目录：推理模板以 `dirs`（`limit_bytes`）声明，与 KV 磁盘层同一机制、两种生命周期；节点在运行时挂载根下按部署（id + 创建秒）持有，跨实例重建保留；部署删除后 server 广播释放，离线节点经 hello 上报、重放回答；准入按 dirs 与 KV 磁盘上限之和加磁盘保留 | 2026-11-19 | 已接受 |
| [0078](0078-multi-node-peers-file.md) | 多机部署的每个 rank 带一份只读 peers 文件（`${AISEED_PEERS_FILE}` 与同名 env，`proto.PeersFile`，字段沿用启动变量与网络词汇）：放置时由 server 生成、随期望状态保存，agent 写文件并只读挂载在归平台的 `/aiseed` 下，按能力 `launch.peers_file` 下发 | 2026-11-19 | 已接受 |
| [0079](0079-engine-metrics-on-a-separate-port.md) | 引擎指标可在 API 端口之外的第二个端口上：模板写 `api.metrics.port: separate`（不写端口号），平台与 API 端口一起保留并以 `${AISEED_METRICS_PORT}` 给出；端口随期望状态（`metrics_port`）与实例 `ports` 存下，取部署快照，headless rank 为 0；agent 改抓该端口；声明与变量必须成对（`CATALOG_METRICS_PORT_*`） | 2026-11-20 | 已接受 |
| [0080](0080-cluster-engine-behind-a-runtime-seam.md) | 集群引擎留在开源仓库、收进自己的包，经 `cli.Options` 以一个运行时值传给 server（零值是单机 SQLite，`cmd/aiseed` 不链接 go-dqlite）；生产代码去掉 `dqlite` 构建标签与 15 个存根文件，接口取 `app` 的 `haRuntime` 与三个入口、`store` 的数据库后端、`cluster` 的两个构造；`nosqlite3` 改为统一的构建开关；分五步实施，未采纳整体移到企业仓库 | 2026-11-21 | 已关闭，未实施（2026-11-27 控制面集群运行时整体退役） |
| [0081](0081-role-gated-plugin-routes.md) | 插件路由按角色授权：路由在清单里声明 `access: role`（清单 schema 2），没有授予时只对平台管理员开放；角色与动作由两张特权授权表推送（`roles.bindings` 把用户 id 绑到角色，`roles.plugin_actions` 把角色绑到路由动作），角色名按键独占；在 `authorizeDynamic` 按快照执行，拒绝回 403 `PLUGIN_ACTION_FORBIDDEN`；核心路由不在内 | 2026-11-22 | 已接受，尚未实施 |
| [0082](0082-vendor-and-runtime-seams.md) | 厂商与运行时各有一个接缝：厂商的一切写在它自己的定义里（`accelerator` 的 `vendorSpec`），没声明的运行时与功能一律拒绝；`Probe` 的公共流程归 `gpu.probeCards`；厂商授予带类型的 `runtime.DeviceGrant`，各运行时驱动自己渲染；运行时驱动在 `runtime.Drivers()` 一处登记并声明容器看到哪些设备；编译期显式登记，不做运行时厂商插件 | 2026-11-24 | 提议中 |
| [0083](0083-ha-via-external-store-and-leases.md) | 高可用走外部数据库与租约，不复活集群运行时：数据面 active-active（网关独立部署、路由快照）+ 控制面 active-standby（MySQL `control_lease` 领导权、`agent_session_lease` 会话租约落实 ADR 0074 的连接权威、`bus_event` 序列表重放 payload-free 事件）；观测外置 VM/VictoriaLogs，全部经 `RuntimeBackend`/`tsdb.Store`/`plane.Source` 既有接缝值注入，状态存储（`store`）零值仍是单机 SQLite（**观测存储例外：指标/日志已由 0085/0086 落地为 VM/VL 唯一存储，不再可选外置**）；agent 与协议零改动；分三阶段各自独立回滚 | 2026-12-01 | 提议中（HA 整体未实施；观测部分由 0085/0086 先行落地） |
| [0084](0084-metrics-sidecar-forward-to-victoriametrics.md) | 指标旁路转发到 VictoriaMetrics：`obsingest.OnSamples` 上挂第二个消费者（叶子包 `metricforward`），VM `/api/v1/import` JSON line 编码零新依赖，`metrics.db` 主路径与 72h 保留不动；失败只丢转发副本（有界队列+计数），配置热切换照抄 telemetry_export 三件套；与 0083 阶段 1 在「主存储替换」处汇合，是单机形态的近期出口 | 2026-12-01 | 已被 0085 取代，旁路机制退役（标题与正文的「主存储不动」「metrics.db 照写」「72h 保留」均为当时的历史决策，已不成立）；其编码/重试/SafeTransport 能力迁入 `tsdbvm`，机制说明见 0085 |
| [0085](0085-metrics-victoriametrics-only.md) | 监控指标只有 VictoriaMetrics 一个存储：**`metrics.db` 退役，无 sqlite/shadow/组合形态，无读源开关**（与 0086 日志侧同构；早期三态开关草案已被放弃，理由见背景——双形态成本、shadow soak 收益被契约测试取代、单存储让可靠性模型清晰）；`obsingest` 直接写 `tsdbvm`，`metricforward` 旁路退役、能力迁入 `tsdbvm`；`tsdbvm` 读写完整实现 `tsdb.Store`（写 `/api/v1/import`、读 `/api/v1/export`——`query_range` 的 rollup+ephemeral+latencyOffset 与 SQLite 语义不符）；写入失败重试 + 磁盘 spool + 可见降级；显式修订 0083 对指标的零值承诺 | 2026-12-03 | 已接受（已实施） |
| [0086](0086-logs-store-victorialogs-and-ui.md) | 日志存储替换为 VictoriaLogs 并重做查询界面：**VL 是唯一日志存储，无 SQLite/shadow/组合形态**（与 0085 同为单存储直切，只是日志侧的 rowid 锚点与分词差异使过渡形态连伪命题都不成立）；新叶子包 `logsvl` 完整实现 `logstore.Store`（Append 直写 `/insert/jsonline` 平铺字段 + FTS5→LogsQL 转换器），`Context` 接受时间窗口降级；前端做视图切换（列表/表格/分组/JSON）+ 后端 `stats by` 全局分组 + ANSI 解析 + 5 色直方图 + 字段点选，不做语法编辑器与常驻卡片；契约测试 9 用例含写读闭环 | 2026-12-02 | 已接受（已实施；`logstore` 的 SQLite 实现冻结保留给迁移命令与契约测试） |
| [0087](0087-embedded-vm-vl.md) | VM/VL 随包内置为本地子进程：**两阶段启动**（解析只判定 `stored`/`config`/`local` 模式、零副作用；仅本地模式才拉起子进程，绝不因"先起进程"白占端口与 `DataDir/vm` 目录锁）；端口由子进程 `/health` + stderr 自证可用，不预绑探测；**启动期 fail-fast、运行期退避重启不退服**；保留期（`vm_retention_days`/`vl_retention_days`，1–365 天，默认 30 与 `monitorWindowMax` 同源）在控制台配置后重启子进程生效，**缩短不可逆须二次确认**；二进制不进 git（`victoria/` 忽略，`manifest.txt` pin 版本与 SHA256 + `make fetch-victoria`）；不 embed，随包独立分发，升级写盘用临时文件 + rename | 2026-12-03 | 已接受（已实施） |
| [0088](0088-shared-node-enrollment-token.md) | 普通节点复用站点级共享注册命令：全局节点 UUID 判重，已存在 UUID 仅在固件同机例外下回发凭据；GET 沿用读权限、生成/轮换/吊销限管理员；保留克隆身份检测与凭证安全约定，K8s/Slurm 与 `server_dial` 路径不变 | 2026-12-07 | 已接受（2026-12-09 撤回未实施的 Cluster/租户终态，由 0089 取代该部分） |
| [0089](0089-model-and-api-management-boundaries.md) | 模型与 API 管理沿用部署、调优与评测主线；复用现有模型、服务名和用户归属；撤回 0088 的组织终态预留，稳定模型服务、准入、外部 API、多租户与计费按实际需求分别决策 | 2026-12-09 | 已接受（演进边界；有效期、续期与暂停已实施，其余能力按独立增量交付） |
| [0090](0090-inference-token-expiration.md) | 推理 API 令牌创建时按日历设置期限，每条外部鉴权成功路径及热缓存均检查到期；已接受任务继续按原生命周期和当前部署范围执行，续期只延长现有期限，迁移保留旧令牌与降级保护 | 2026-12-09 | 已接受（已实施） |
| [0091](0091-inference-api-key-suspension.md) | 推理 API 令牌可暂停与恢复：暂停只阻断新的 `/v1` 外部鉴权并立即失效热缓存，原密钥与权限不变，已接受任务和已开始流不被隐式取消 | 2026-12-09 | 已接受（已实施） |
| [0092](0092-pre-routing-rejection-diagnostics.md) | 公网 `/v1` 的路由前拒绝用响应 request ID 可反查：独立有界队列与明细采样，每日 `rej_`/`rejcnt_` 表，只存阶段/稳定码/状态/入口/路径/已确认身份，不存请求体或 trace ID；flush 与请求记录共享事务 | 2026-12-09 | 已接受（已实施） |
| [0093](0093-inference-api-key-admission-limits.md) | 推理 API 令牌准入保护：`api_keys` 增加 `max_concurrent`/`max_rpm` 两列，代理进程内原子并发计数与 60 秒滑动窗口，认证后路由前检查，超限返回 429 并记入 `admission` 拒绝阶段；管理接口仅管理员，不取消已接受工作 | 2026-12-10 | 已接受（已实施） |
| [0094](0094-served-name-takeover.md) | 服务名接管：`POST /deployments/{id}/takeover` 在单个事务内把 A 的对外模型名与 `api_key_deployments` 授权移到就绪的 B，A 保留运行但无服务名，调用方与令牌无需改动；回退即反向再执行一次；是稳定模型服务身份（ADR 0089 决策 2）的第一步，不含自动编排 | 2026-12-10 | 已接受（已实施） |
| [0095](0095-container-resources-and-host-access.md) | 推理容器的资源上限与宿主访问边界 | 2026-12-12 | 已接受，待实施 |
| [0096](0096-image-version-capabilities.md) | 镜像版本承载已知运行能力与兼容限制 | 2026-12-12 | 已接受，待实施 |
| [0097](0097-benchmark-conflict-queue.md) | 评测冲突由持久化队列与事务准入协调 | 2026-12-12 | 已接受，待实施 |
| [0098](0098-node-upgrades-and-connection-operations.md) | 节点升级排空、连接地址管理与四层入口 | 2026-12-12 | 已接受，待实施 |
| [0099](0099-storage-remount-and-model-operations.md) | 存储重新挂载与模型目录的受控管理 | 2026-12-12 | 已接受，待实施 |
| [0100](0100-deployment-routes-and-gateway-cooperation.md) | 部署专属地址、自带 API 路由与繁忙协作 | 2026-12-12 | 已接受，待实施 |
| [0101](0101-assistant-controlled-changes.md) | AI 助手通过现有用例执行受控修改 | 2026-12-12 | 已接受，待实施 |
| [0102](0102-additional-accelerator-families.md) | 新增天数智芯、摩尔线程与沐曦接入 | 2026-12-12 | 已接受，待实施 |
| [0103](0103-tenant-identity-and-resource-governance.md) | 租户、账号与资源治理的独立实施边界 | 2026-12-12 | 实施中（首期尚未完成验收；仅全新安装） |
| [0104](0104-local-adr-decision-records.md) | 决策记录随功能变更在本仓库 ADR 中强制校验 | 2026-12-12 | 已接受（已实施） |
| [0105](0105-benchmark-error-code-declarations.md) | 评测失败码沿用统一消息产地，文案校验解析显式别名 | 2026-12-13 | 已接受 |
| [0106](0106-ai-assistant-model-sources.md) | AI 助手支持外部集成与内部推理服务两类模型来源 | 2026-12-21 | 实施中（租户配置与上下文定向验证，完整验收待完成） |
| [0108](0108-sqlite-mysql-database-backends.md) | 主库与长期统计支持 SQLite/MySQL 双后端，`ux.db` 首期保持本地 SQLite | 2026-12-30 | 已接受，待实施 |

说明：0012–0014 原分别与 0004、0004、0006 撞号，2026-09-03 整理时按创建顺序重新编号；历史提交信息与 MR 描述中的旧编号不再准确。原 0024（节点网络对象）同理，因与数据面 lane 的 0024 撞号，2026-09-30 改为 0030；此前引用「ADR 0024」指网络对象的文字已随之更新，`CLAUDE.md` 与 `todo.md` 中的「ADR 0024」指数据面 lane。
