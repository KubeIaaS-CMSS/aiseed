# 部署 VictoriaMetrics 指标存储

VictoriaMetrics 是平台监控指标的**唯一存储**（见 [ADR 0085](../adr/0085-metrics-victoriametrics-only.md)）：所有 agent 上报的指标写入这里，控制台监控页也从这里读取。没有本地 SQLite 回退。

指标存储有两种形态：**默认用随包内置的本地子进程**（Linux，开箱即用），或**指向自备的 VictoriaMetrics 实例**（本机或其他机器）。两者都不配、且安装包没有内置二进制时，server 会拒绝启动并在错误信息里给出需要配置的项名。

本文覆盖两类部署：本地内置模式的启用与约束、自备实例的准备、让 server 指向它、验证读写，以及写入可靠性（重试与磁盘缓冲）。

## 本地内置模式（默认）

Linux 发布包自带 VictoriaMetrics 与 VictoriaLogs 二进制（ADR 0087），`aiseed install` 会把它们复制到数据目录的 `victoria-bin/`。**当 `server.yaml` 与设置页都没有配置存储端点时，server 自动以本地模式拉起这两个子进程**，无须 Docker 或外部依赖：

- 只监听 `127.0.0.1`：VM 默认 `19428`、VL 默认 `19429`，不对外暴露；被占用时自动向后试最多 10 个端口，实际端口写入日志并经 API 回显到设置页。可用 `server.yaml` 的 `victoriametrics_port` / `victorialogs_port` 改默认端口（见[配置参考](../reference/configuration.md)）。
- 数据落在 `<data_dir>/victoria-data/vm/` 与 `<data_dir>/victoria-data/vl/`；日志写入 server 日志（标注 `source=victoriametrics` / `source=victorialogs`）。
- 保留期由设置页「数据保留」卡片的 `vm_retention_days` / `vl_retention_days` 控制（默认 30 天，范围 1–365），保存后 server 用新参数重启子进程生效，重启期间写入走磁盘缓冲不丢数据。最小可用磁盘空间由 `min_free_disk_space_mb` 控制（默认 10240 MB）。
- 子进程崩溃时 server 指数退避重启（1s–30s），期间写入走缓冲；**不会因观测存储故障退出 server**。只有启动阶段起不来才 fail-fast。
- server 停止时先取消指标和日志写入的重试退避，最终批次仍投递，暂时失败则留在磁盘缓冲；排空请求与队列后再停止 VM/VL。Linux 上直接强制结束 server 也会结束其 VM/VL 子进程，释放目录锁；强制结束不保证刷新尚在内存中的数据。

几点约束：

- **本地内置模式仅 Linux**，macOS 发布包不带这两个二进制；Mac 上需按下面自备实例。
- **本地内置与外部端点是显式模式**：设置页保存「内置」或「外部」后立即切换并跨重启生效；显式「内置」优先于 `server.yaml`，「外部」要求非空 http(s) 端点。`server.yaml` 是没有设置页记录时的继承来源，GET 返回 `mode:"config"` 和继承端点；设置页将其显示为只读来源提示，不能保存成这个值。切换时设置页会提示两种模式的历史数据不迁移。
- **同一数据目录只支持一个 server 实例**（两个进程会争存储目录锁与端口）。HA 部署要么给每个实例独立数据目录，要么统一用外部端点。
- 内置二进制的来源是 `victoria/manifest.txt` 固定的版本与 SHA-256（VM v1.157.0、VL v1.55.0）；随发布包分发，不进 git。自建发布包时用 `make fetch-victoria-all` 准备，`VICTORIA_MIRROR` 可指向离线镜像，详见[发布指南](../dev/release.md#内置-vmvl-二进制)。

本地模式下无需做下面的「让 server 指向它」配置，直接从[验证](#3-验证)开始；若监控页/日志页无数据，先看 server 日志里的 `source=victoriametrics` / `source=victorialogs` 行确认子进程是否正常。

## 1. 起 VictoriaMetrics（自备实例）

推荐与 server 同机部署（官方单二进制，资源占用低）。用 Docker：

```bash
docker run -d --name victoriametrics \
  --restart unless-stopped \
  -p 127.0.0.1:8428:8428 \
  -v victoriametrics-data:/victoria-metrics-data \
  victoriametrics/victoria-metrics:v1.115.0 \
  -retentionPeriod=100y -search.latencyOffset=0s
```

两个参数与平台的读语义相关：

- `-retentionPeriod`：指标的保留期由 VM 决定，平台不再本地清理。设长一些（监控页自定义范围最长 30 天，按需给到月级即可，示例里的 `100y` 表示不删）。
- `-search.latencyOffset=0s`：关闭 VM 的「成熟门槛」，让刚写入的样本立即可读，与平台的实时刷新节奏一致。

绑定 `127.0.0.1` 表示只有本机 server 访问；跨机部署时改为内网地址并按需加鉴权（VM 原生支持 `httpauth.*` 与反向代理，平台侧可以把鉴权放在 header 里，见下文）。

HA 与多副本：平台的写路径按「接受即可删」的语义直写 VM，不感知副本。多副本时在 VM 前面放负载均衡（如 vmselect/vminsert 的集群版或 Nginx），server 只配一个入口地址。

## 2. 让 server 指向它

两个途径可以切换；没有设置页记录时使用 `server.yaml`，设置页保存的显式模式优先：

- **server.yaml**（部署默认值，重启不丢）：

  ```yaml
  metrics_victoriametrics_url: http://127.0.0.1:8428
  # 需要鉴权时：
  # metrics_victoriametrics_headers:
  #   Authorization: Bearer <token>
  ```

- **控制台**：设置 → 集成 → 「指标存储（VictoriaMetrics）」选择「内置」或「外部」。「外部」填 VM 基址（如 `http://vm.example.com:8428`），保存后立即生效，也可以先用「测试」验证连通；「内置」不显示或编辑本地 loopback 端点。设置页对应 API 是 `PUT /api/v1/metrics-forward`（历史命名，语义已是「指标存储端点」）。

server 启动时读取显式设置：设置页保存的 `local` 走[本地内置模式](#本地内置模式默认)，`external` 用其端点；没有设置页记录时用 server.yaml；两者都没有时走本地内置模式，若内置二进制也不存在才拒绝启动并提示 `metrics_victoriametrics_url: the metrics store endpoint is not configured`。日志侧同理（`logs_victorialogs_url`）。

## 3. 验证

1. server 启动后，访问 server 的 `/metrics`（Prometheus 文本格式），应看到 `aiseed_metrics_write_forwarded_total` 在增长——这是写入 VM 成功的样本计数。
2. 打开控制台「监控中心」，接入节点后应出现集群与服务指标。
3. 直接查 VM：`curl 'http://127.0.0.1:8428/api/v1/export?match[]=aiseed_gpu_utilization&start=0&end=<now_ms>'`，能返回 JSON 行即为通。

## 4. 写入可靠性：重试与磁盘缓冲

VM 短暂不可达不会丢指标：

- 瞬时失败（连接失败、429/502/503/504）按 `Retry-After` 重试；
- 重试仍未送达的批次落在 server 数据目录的 `data/metric-spool/`（默认上限 2 GiB），后台持续按写入顺序补发；
- 缓冲有待补数据时，设置页的指标存储卡片显示「本地缓冲」，`/metrics` 的 `aiseed_metrics_write_dropped_total`（累计丢弃）与 `aiseed_metrics_spool_bytes`（缓冲占用）可用于告警。

只有缓冲满了或样本被 VM 终态拒绝（4xx）才会真正丢弃，两种情况都计入 `dropped`。恢复顺序为先补发旧数据、再写新数据；同一序列同一时间戳重复写入对 VM 幂等（后写胜出）。

## 5. 相关

- 指标保留期归 VM 的 `-retentionPeriod`；控制台「数据保留」设置只作用于日志与长期统计。
- 历史上存在过的 `data/metrics.db` 已不再使用，确认备份后可手动删除。
- 日志侧的 VictoriaLogs 部署与迁移见 [ADR 0086](../adr/0086-logs-store-victorialogs-and-ui.md)。
