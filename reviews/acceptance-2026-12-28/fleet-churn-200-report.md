# 200-node fleet redeploy churn（阶段二 P0-4）

日期：2026-12-28

## 预检
目标主机 `<test-host>`（x86_64，Ubuntu，Docker 29.10.0，Node v18.19.1）；未安装任何开发环境。远端无 Go（`go: command not found`）。

## 执行命令
本机编译 Linux amd64 二进制后上传：

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o /tmp/aiseed-linux ./cmd/aiseed
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o /tmp/fleet-host-linux ./test/l2/cmd/fleet-host
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -tags=multiproc -o /tmp/l2.test ./test/l2
```

远端执行（原始命令）：

```sh
AISEED_TEST_PERF=1 AISEED_FLEET_NODES=200 AISEED_FLEET_CHURN_NODES=100 AISEED_FLEET_ROUNDS=2 AISEED_FLEET_SERVER_BIN=/tmp/aiseed-linux AISEED_FLEET_HOST_BIN=/tmp/fleet-host-linux AISEED_FLEET_WORK_DIR=/tmp/aiseed-churn AISEED_FLEET_PROCESS_LOGS=1 AISEED_FLEET_READS=1 AISEED_FLEET_MAX_SERVER_RSS_MIB=2048 AISEED_FLEET_MAX_SERVER_CPU_SECONDS=600 /tmp/l2.test -test.v -test.run TestFleet1000NodesRedeployChurnAcrossProcesses -test.timeout 60m
```

## 首次结果（bundle 缺失）
首次尝试在启动控制面前失败：`missing executable /Users/shenwei/github/aiseed/victoria/vm/victoria-metrics-prod-amd64; run make fetch-victoria`。日志：远端 `/tmp/aiseed-churn/run/test.log`。

## amd64 bundle 补齐
按 `scripts/fetch-victoria.sh` 与 `victoria/manifest.txt` 的已定义来源执行 `AISEED_VICTORIA_ARCH=amd64 ./scripts/fetch-victoria.sh`。脚本从 manifest 固定的 GitHub release URL 下载并校验成员 SHA256（VM v1.157.0、VL v1.55.0），成功获取两个 bundle；上传到远端临时目录 `/tmp/aiseed-build/victoria/{vm,vl}`。未安装 Go/Node/Docker。

## 200 节点正式结果
**PASS**。远端日志：`/tmp/aiseed-churn2/test.log`；运行目录：`/tmp/aiseed-churn2/run-1798434205`。

- fleet=200，churn=100，rounds=2；200 次部署，0 次未进入 running
- 掉线重连 0；heartbeat stale 0；每部署事件最多 7（预算 20）
- onboarding 0→100：46.633s；onboarding 100→200：6m3.551s
- GET /deployments p50=57ms，p99=97ms；events p50=2ms，p99=4ms
- quiesced GET /deployments：62ms/100 deployments；数据库增长 2.6 MiB
- server RSS=260.7 MiB，峰值 386.0 MiB（预算 2048 MiB）；churn CPU=36.2s（预算 600s）
- fleet RSS=162.8 MiB，churn CPU=3.5s

测试总时长 426.74s，退出码 0。阶段1未提交改动未覆盖，未 commit。

## 当前工作树复测

新云主机在定向 race 和 vet 完成后，单独跑 200 节点、每轮 churn 100、共 2 轮。隔离日志 `aiseed-tenant-final-fleet.GmQUY2/evidence/fleet.log`，SHA-256 `d7742d344a32d33df6ec5dc4bf237c617d42ecbbe4cd48dc6368626c06e5f73f`；退出 0，482.497s。两轮共 200 次部署均进入 running，掉线重连 0，heartbeat stale 0，每部署最多 7 条事件（预算 20）。

| 指标 | 前一轮 | 当前工作树 |
| --- | ---: | ---: |
| Churn 服务端 CPU 时间 | 36.2s | 44.6s |
| 服务端峰值 RSS | 386.0 MiB | 364.3 MiB |
| 部署列表 p99 | 97ms | 107ms |
| 无并发写入时的部署列表请求 | 62ms | 55ms |
| 数据库增长 | 2.6 MiB | 2.7 MiB |

两轮均低于 600s CPU 和 2048 MiB RSS 预算。当前观测到 CPU 时间增长约 23%、部署列表 p99 增长 10ms、峰值 RSS 下降 21.7 MiB；单次对比不足以归因。用例未启用 GPU 库存的并发读取，不覆盖千节点规模。
