# 部署 VictoriaMetrics 指标存储

VictoriaMetrics 是平台监控指标的**唯一存储**（见 [ADR 0085](../adr/0085-metrics-victoriametrics-only.md)）：所有 agent 上报的指标写入这里，控制台监控页也从这里读取。没有本地 SQLite 回退，因此**没有配置指标存储的 server 会拒绝启动**，并在错误信息里给出需要配置的项名。

本文覆盖单机与 HA 两类部署的指标存储准备：起一个 VictoriaMetrics 实例、让 server 指向它、验证读写，以及理解写入可靠性（重试与磁盘缓冲）。

## 1. 起 VictoriaMetrics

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

两个途径，二选一即可；都配置时**控制台里保存的设置优先**：

- **server.yaml**（部署默认值，重启不丢）：

  ```yaml
  metrics_victoriametrics_url: http://127.0.0.1:8428
  # 需要鉴权时：
  # metrics_victoriametrics_headers:
  #   Authorization: Bearer <token>
  ```

- **控制台**：设置 → 集成 → 「指标存储（VictoriaMetrics）」，填 VM 基址（如 `http://127.0.0.1:8428`），保存后立即生效，也可以先用「测试」验证连通。设置页对应 API 是 `PUT /api/v1/metrics-forward`（历史命名，语义已是「指标存储端点」）。

server 启动时读取两者：设置里有端点用设置，否则用 server.yaml；都为空则拒绝启动并提示 `metrics_victoriametrics_url: the metrics store endpoint is not configured`。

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
- 历史上存在过的 `data/metrics.db` 已不再使用，可直接删除。
- 日志侧的 VictoriaLogs 部署与迁移见 [ADR 0086](../adr/0086-logs-store-victorialogs-and-ui.md)。
