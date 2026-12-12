---
title: "新增天数智芯、摩尔线程与沐曦接入"
status: "已接受，待实施"
created: 2026-12-12
decision: "按现有厂商定义与探测驱动接缝接入三家，逐项声明已有证据支持的能力，MetaX 保持仅探测与监控。"
rejected: "运行时内添加厂商分支会破坏设备授予边界；厂商工具能列卡不代表可推理；把监控接入写成完整支持会误导部署。"
---

# ADR 0102: 新增天数智芯、摩尔线程与沐曦接入

日期：2026-12-12 · 状态：已接受，待实施

## 范围与现状

对应第 8 项。依据[厂商接入规范](../dev/add-accelerator-vendor.md)与 ADR 0082，在现有厂商之外增加 Iluvatar/Corex、Moore Threads/MUSA 与 MetaX/MACA 身份与驱动。

## 决策

1. 身份、PCI 事实、运行时与功能能力只在 `internal/accelerator` 的每家定义中；驱动位于 `internal/agent/gpu`，登记到现有 defaultProbers，不新增调度厂商分支。
2. Iluvatar 使用 ixsmi，按已有上游证据声明 Docker；Moore Threads 使用 mthreads-gmi，按已有上游证据声明 Docker/nerdctl/runveil；MetaX 使用 mx-smi，未具备推理运行时证据前 runtimes 为空，仅提供识别、指标与平台外进程事实。
3. 兼容版 nvidia-smi 不得抢占厂商选择。显式偏好与现有厂商自动优先级保留并测试。
4. 设备授予只产带类型 DeviceGrant，按 runtime.Target 设备视图适配，不比较运行时名称。探测、授予和采集必须核对卡身份基线，序号漂移时拒绝指错卡。
5. fixture 保留真实工具原始输出与出处，覆盖空/部分/乱码/截断、权限错误、超时、序号漂移、拓扑不可得。日志不包含测试机地址或凭据。
6. 字典、图标、en/zh、硬件目录与生成支持矩阵同步，没声明就是不支持；本地未执行的真机部署与对话标明未执行，不以离线 fixture 代替。
7. 内置模型与镜像只引用符合本仓库命名和公网拉取规约的已存在发布件，不将尚未发布的 aiseed 镜像标签作为可拉取事实。
8. 必须修改共用设备接缝时，拆为独立的前置改动，回归既有厂商；不放宽架构预算与厂商定义检查。

## 实施与验收

- [ ] 三家定义、探测/指标/设备授予、拓扑与原始 fixture。
- [ ] 选择优先级、授予身份变化、部分响应与超时取消。
- [ ] 字典精确 JSON、生成矩阵、图标与 en/zh UI。
- [ ] vendor 自洽测试、指标注册、架构、race、完整 Make/L2/L3。
- [ ] 按每家已声明运行时核对真实非 0 卡、非连续卡、未授予卡不可访问、启动与对话；可用硬件之外如实登记未执行。

## 后果

扩大异构资源接入范围；支持范围仍以逐项证据为界，MetaX 识别不构成模型部署资格。

## 上游来源

以 [gpuworks 32d54b3](https://github.com/flitai-io/gpuworks/tree/32d54b3e1bb672eb2c170d568501008d38555489) 为比对快照，参照其 [Iluvatar 定义](https://github.com/flitai-io/gpuworks/blob/32d54b3e1bb672eb2c170d568501008d38555489/internal/accelerator/iluvatar.go)、[Moore Threads 定义](https://github.com/flitai-io/gpuworks/blob/32d54b3e1bb672eb2c170d568501008d38555489/internal/accelerator/mthreads.go)、[MetaX 定义](https://github.com/flitai-io/gpuworks/blob/32d54b3e1bb672eb2c170d568501008d38555489/internal/accelerator/metax.go)及各自驱动原始夹具。移植须保留这些证据的适用范围，并单独记录 aiseed 环境的实际验证结果。

