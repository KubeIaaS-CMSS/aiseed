---
title: "新增天数智芯、摩尔线程与沐曦接入"
status: "探测与监控已实施，工作负载能力待验收"
created: 2026-12-12
decision: "三家先开放识别与监控；Iluvatar 与 Moore Threads 的运行时以及 sleep、PD、PP 在补齐逐项硬件验收证据前不声明，MetaX 也不承载工作负载。"
rejected: "运行时内添加厂商分支会破坏设备授予边界；将上游定义注释或 CLI 采集当作逐项推理验收报告会误导部署；未证实的运行时与功能不得沿用为公开能力。"
---

# ADR 0102: 新增天数智芯、摩尔线程与沐曦接入

日期：2026-12-12 · 状态：探测与监控已实施，工作负载能力待验收

## 范围与现状

对应第 8 项。依据[厂商接入规范](../dev/add-accelerator-vendor.md)与 ADR 0082，在现有厂商之外增加 Iluvatar/Corex、Moore Threads/MUSA 与 MetaX/MACA 身份与驱动。

## 决策

1. 身份、PCI 事实、运行时与功能能力只在 `internal/accelerator` 的每家定义中；驱动位于 `internal/agent/gpu`，登记到现有 defaultProbers，不新增调度厂商分支。
2. Iluvatar 使用 ixsmi；Moore Threads 使用 mthreads-gmi；MetaX 使用 mx-smi。三家 runtimes 均为空，先提供识别、指标与可采集的平台外进程事实。Iluvatar Docker、Moore Threads Docker/nerdctl/runveil 及 sleep/wake、PD、PP 没有满足接入规范的逐项验收报告，暂不开放。
3. 兼容版 nvidia-smi 不得抢占厂商选择。显式偏好与现有厂商自动优先级保留并测试。
4. 设备授予只产带类型 DeviceGrant，按 runtime.Target 设备视图适配，不比较运行时名称。探测、授予和采集必须核对卡身份基线，序号漂移时拒绝指错卡。
5. fixture 保留真实工具原始输出与出处，覆盖空/部分/乱码/截断、权限错误、超时、序号漂移、拓扑不可得。日志不包含测试机地址或凭据。
6. 字典、图标、en/zh、硬件目录与生成支持矩阵同步，没声明就是不支持；本地未执行的真机部署与对话标明未执行，不以离线 fixture 代替。
7. 内置模型与镜像只引用符合本仓库命名和公网拉取规约的已存在发布件，不将尚未发布的 aiseed 镜像标签作为可拉取事实。
8. 必须修改共用设备接缝时，拆为独立的前置改动，回归既有厂商；不放宽架构预算与厂商定义检查。

## 实施与验收

- [x] 三家定义、探测/指标、拓扑与原始 fixture；设备映射准备为私有适配器，公开授予入口按声明拒绝工作负载。
- [x] 选择优先级、授予身份变化、部分响应与超时取消。
- [x] 字典精确 JSON、生成矩阵、图标与 en/zh UI。
- [ ] vendor 自洽测试、指标注册、架构、race、完整 Make/L2/L3。
- [ ] 按每家已声明运行时核对真实非 0 卡、非连续卡、未授予卡不可访问、启动与对话；可用硬件之外如实登记未执行。

本次只声明固定上游快照原始工具采集能支持的身份与监控事实，来源记录在 `internal/agent/gpu/testdata/additional-vendors-provenance.md`。本地已验证三家解析、身份漂移拒绝、监控和 UI 字典。设备映射准备代码通过私有适配器保留离线身份与设备视图测试；公开入口在任何已知运行时上均返回 `ACCELERATOR_RUNTIME_UNSUPPORTED`，server 也在调度前拒绝。

上游定义声称的 Iluvatar Docker 和 Moore Threads 各运行时、sleep/wake、PD、PP 不能用定义本身或 CLI 采集作为验收证据，因此全部暂不声明。重新开放每一项前，必须补齐同一组合的机器标识、卡型号、驱动/用户态版本、镜像摘要、实际命令与结果；每个运行时还要证明非 0 卡、非连续卡、未授予卡不可访问、真实引擎启动与对话，sleep/wake、PD、PP 分别证明完整行为。此后更新定义、精确 wire/生成矩阵与对应回归，不凭一个组合外推其他组合。

未在 aiseed 环境执行三家真实硬件上的选卡隔离、引擎启动和对话。完整 Make/L2/L3 与 Linux 全包回归由集成验收补齐。

共用自动选择接缝与 PCI 型号检查的真实 class 修正分别作为独立前置补丁交付。没有修改运行时驱动、调度器、架构预算或厂商一致性检查。

## 后果

扩大异构资源接入范围；支持范围仍以逐项证据为界，MetaX 识别不构成模型部署资格。

## 上游来源

以 [gpuworks 32d54b3](https://github.com/flitai-io/gpuworks/tree/32d54b3e1bb672eb2c170d568501008d38555489) 为比对快照，参照其 [Iluvatar 定义](https://github.com/flitai-io/gpuworks/blob/32d54b3e1bb672eb2c170d568501008d38555489/internal/accelerator/iluvatar.go)、[Moore Threads 定义](https://github.com/flitai-io/gpuworks/blob/32d54b3e1bb672eb2c170d568501008d38555489/internal/accelerator/mthreads.go)、[MetaX 定义](https://github.com/flitai-io/gpuworks/blob/32d54b3e1bb672eb2c170d568501008d38555489/internal/accelerator/metax.go)及各自驱动原始夹具。移植须保留这些证据的适用范围，并单独记录 aiseed 环境的实际验证结果。

