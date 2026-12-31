# AISeed v26.13.2 上游第 1 批合入记录

> 文档状态：持续维护
>
> 记录范围：`dev-single` 基线上的 GPUWorks v26.13.2 上游合入工作。
>
> 命名约束：非容器镜像上下文中的 `gpuworks` 统一替换为 `aiseed`，并保持大小写对应；容器镜像名暂不替换。

## 1. 批次总览

| 批次 | 状态 | 说明 |
|---|---|---|
| 第 0 批：基线品牌清理 | **已完成** | 提交并推送至 `dev-single` |
| 第 1A 批：推理目录 gzip 稳定性 | **已完成** | 已创建批次分支并通过 inferencecatalog 测试 |
| 第 1B 批：Docker 创建超时清理 | **已完成** | 基于 aiseed runtime 增加 launch attempt 归属与延迟清理 |
| 第 1C 批：昇腾宿主 TDT 误判 | **已完成** | 基于 aiseed smoke 流程增加宿主平台误判识别 |
| 第 1D 批：日志分区、锚点和参数校验 | **已完成** | logstore 缺失分区、anchor scope 与 API 参数校验均已完成 |

## 2. 当前分支与基线

### 基线

```text
分支：dev-single
第 0 批提交：464096a23af6b582e01b4ab043fa0818d6f5eaed
提交说明：chore: normalize upstream branding to aiseed
```

### 第 1A 批分支

```text
分支：integrate/gpuworks-v26.13.2-stability
远程：origin/integrate/gpuworks-v26.13.2-stability
```

PR 地址：

```text
https://github.com/KubeIaaS-CMSS/aiseed/pull/new/integrate/gpuworks-v26.13.2-stability
```

第 1 批相对 `dev-single` 的提交：

```text
c6840c9cd  Merge pull request #1453 from flitai-io/fix/gwks-1306-catalog-digest
dbd115826  fix: adapt catalog stability tests to aiseed
f7e1fae60  fix: reconcile Docker runs by launch attempt
d822f3889  fix: ignore Ascend host platform lookup noise
c768459d8  fix: scope log context anchors and missing partitions
```

## 3. 已完成内容

### 3.1 第 0 批：基线品牌清理

**状态：已完成**

提交：

```text
464096a23af6b582e01b4ab043fa0818d6f5eaed
```

处理内容：

- 将非镜像上下文中的 `gpuworks` 替换为 `aiseed`；
- 更新测试数据来源说明和迁移兼容性注释；
- 保留容器镜像 `gpuworks/bianque:test`，符合“容器镜像暂不替换”的约定。

### 3.2 第 1A 批：推理目录 gzip 稳定性

**状态：已完成**

上游来源：

```text
2920884a4a08ec772913df7ef25dd5c397f32c06
```

本地合入提交：

```text
c6840c9cd
```

主要变更：

- 新增 `internal/server/inferencecatalog/canonicalgzip/`；
- 固定 DEFLATE 压缩输出参数；
- 固定 gzip header 时间戳；
- 保证同一推理目录在不同 Go toolchain 下生成相同归档字节；
- 避免 Go 版本升级导致 catalog digest 漂移；
- 在 `NOTICE` 中补充派生标准库代码的许可证说明；
- 按 aiseed 的 module 路径和代码地图进行适配。

原始上游提交附带的两组测试依赖上游新增的 `Store.PackContext` 接口，而当前 aiseed 不存在该 API。因此没有直接保留这些测试，后续如有需要应基于 aiseed 当前 `PackageStore` / `inferencecatalog` 接口重写等价测试。

适配提交：

```text
dbd115826
fix: adapt catalog stability tests to aiseed
```

## 4. 验证记录

已执行：

```bash
PATH=/usr/local/go/bin:$PATH go test ./internal/server/inferencecatalog/...
```

结果：

```text
ok  aiseed.ai/aiseed/internal/server/inferencecatalog
ok  aiseed.ai/aiseed/internal/server/inferencecatalog/canonicalgzip
ok  aiseed.ai/aiseed/internal/server/inferencecatalog/packages
ok  aiseed.ai/aiseed/internal/server/inferencecatalog/seed
```

已通过：

```bash
git diff --check
git status --short --branch
```

当前工作区干净，第 1A 批分支已推送远程。

## 5. 未完成内容

### 5.1 第 1B 批：Docker 创建超时清理

**状态：已完成**

上游提交：

```text
66375b65d6f259f2ff1546b62f02fbcc8750bbe5
```

上游目标：

- 处理 Docker 创建超时后空 `cidfile`；
- 避免实例永久停留在 `removing`；
- 通过 run attempt 标识避免同名容器误删除；
- 仅清理本次运行实际创建的容器。

当前问题：

上游代码依赖：

```go
WorkloadInspection.Labels
```

当前 aiseed 的 `runtime.WorkloadInspection` 没有 `Labels` 字段，直接 cherry-pick 会编译失败：

```text
info.Labels undefined
```

解决思路：

1. 先检查 aiseed 当前 Docker inspect 返回结构；
2. 明确是否需要为 `WorkloadInspection` 增加带类型的标签字段；
3. 将 run attempt 记录放入当前 pending-run 状态模型；
4. 处理客户端被 kill、容器晚创建、空 cidfile、容器名称复用四种边界；
5. 增加“只删除本次 attempt 创建的容器”的 hermetic 测试；
6. 不直接复制上游测试，按 aiseed runtime 接口重写。

### 5.2 第 1C 批：昇腾宿主 TDT 误判

**状态：已完成**

上游提交：

```text
294f67d0781b4217c1e533bb12a2e0fba1792502
```

上游目标：

- 避免宿主机 TDT 查询其他设备失败时误判目标昇腾卡故障；
- 对 `aclrtSetDevice=507033` 场景进行区分；
- 补充 CANN 日志输出环境变量。

当前问题：

当前 aiseed 已有独立的 Ascend runtime 环境整理和 smoke 流程。直接搬运上游文件可能导致：

- 环境变量重复或命名冲突；
- 与“空环境变量不下发”规则冲突；
- 测试 fixture 与当前实现不匹配；
- 误判逻辑放置在错误的调用层。

解决思路：

1. 以当前 `internal/agent/gpu/ascend_smoke.go` 为入口；
2. 只提取 host platform lookup 的纯判断逻辑；
3. 复用 aiseed 现有的错误类型和环境变量产出机制；
4. 新增 aiseed 自己的输出 fixture 和 table-driven tests；
5. 验证不影响容器内 smoke verdict。

### 5.3 第 1D 批：日志分区、锚点和参数校验

**状态：已完成**

上游提交：

```text
25f6924210eab51a2a7489843196662302b13207
```

上游目标：

- 缺失日志日分区时返回空结果而非 500；
- 日志上下文 anchor 查询遵守 instance/node scope；
- 严格校验 `/logs/search` 与 `/logs/histogram` 参数；
- 拒绝非法 cursor、时间窗口和 limit；
- 拒绝 `from >= to`。

当前问题：

上游日志 API 与 aiseed 当前接口不一致，直接合入出现过以下错误：

```text
dto.Coverage undefined
ErrorLogsCursorInvalid undefined
LogGroup undefined
logsGroups undefined
```

方法签名也不一致：

```text
上游：LogsSearch(context.Context, LogsFilter)
aiseed：LogsSearch(LogsFilter)
```

`LogsContext`、`LogsHistogram` 也存在参数数量差异。

解决思路：

1. 先在 `internal/server/logstore` 层实现缺失分区和 anchor scope 语义；
2. 保持 `matchIndex == -1` 契约；
3. 在当前 `internal/server/api` 错误码体系下重写参数校验；
4. 不引入 aiseed 不存在的 `Coverage`、`LogGroup` 等上游字段；
5. 按当前 `api.Deps` 方法签名重写 API 测试；
6. 将 logstore、API、测试拆成独立提交，便于回滚。

本轮 API 参数校验已完成：

- `from`、`to`、`cursor_ts`、`cursor_id`、`limit`、`bucket` 使用严格数字解析；
- 非法数字、非正 cursor/时间值和非正 limit 返回 HTTP 400；
- `limit` 超过 5000 仍按既有约定截断到 5000；
- `bucket` 合法范围为 1 秒至 24 小时，越界值回退为 60 秒，非法格式返回 400；
- `from >= to` 返回 `QUERY_WINDOW_INVALID`；
- `logs/context` 严格校验 `ts`、`id`、`before`、`after`，保留 VictoriaLogs 的 `id=0` 语义；
- 增加 API 回调未被非法请求调用的回归测试。

验证：

```bash
PATH=/usr/local/go/bin:$PATH go test ./internal/server/api -run 'TestLogs(Query|Context|Histogram|Search)'
```

结果：通过。尝试运行 `./internal/server/api ./internal/server/logstore ./internal/server/app` 时进程因环境资源限制收到 SIGTERM，未将其误记为通过。

## 6. 未采用的合入方式

以下方式明确不采用：

```bash
git merge gpuworks-upstream/master
git checkout gpuworks-upstream/master -- .
git reset --hard gpuworks-upstream/v26.13.2
```

原因：

- 两个仓库没有共同 Git 提交祖先；
- module 路径不同；
- aiseed 已移除退役集群运行时和 dqlite 依赖；
- 上游提交依赖的 API 已经发生结构漂移；
- 全量覆盖会引入大量无关功能和冲突。

采用的策略是：

```text
按功能域选择提交
→ 解决冲突
→ 替换非镜像品牌
→ 适配 aiseed 当前接口与架构约束
→ 运行定向测试
→ 独立提交和独立 PR
```

## 7. 后续管理清单

- [x] 第 0 批基线品牌清理
- [x] 第 1A 批 canonical gzip 稳定性
- [x] 第 1A 批 inferencecatalog 定向测试
- [x] 第 1A 批远程分支推送
- [x] 第 1B 批 Docker pending-run 语义移植
- [x] 第 1C 批 Ascend TDT 误判适配
- [x] 第 1D 批日志分区和 anchor scope 适配
- [ ] 第 1 批全量 `make test`（UI 构建被 safe-delete 批量删除保护阻断）
- [ ] 第 1 批 `make build`（UI 构建被 safe-delete 批量删除保护阻断）
- [ ] 第 1 批 `make check-architecture`（`files_over_600`：10 > 8；其余依赖方向检查通过）
- [ ] 将完成的第 1 批整体合并回 `dev-single`

## 8. 记录规则

后续每个子批次完成后更新本文件：

1. 将对应条目标记为 `[x]`；
2. 记录上游提交、本地提交和远程 PR；
3. 记录实际执行的测试命令和结果；
4. 记录未解决问题，不用“已完成”掩盖失败；
5. 容器镜像名继续按约定保留原始名称。
