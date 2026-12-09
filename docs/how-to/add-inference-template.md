# 添加推理模板

**适用场景**：你有一个已跑通的模型配置，要把它作为推理模板加入目录，让后续部署能直接选中。按"加到哪里"分三条路径，是否改代码、生效范围都不同；本文先给选择依据，再逐条给出步骤。本文中的"随版本更新添加"指把模板写进随二进制分发的**内置目录**，由新版本带到所有安装。

**完成后**：模板出现在控制台「推理模板」页，可按 GPU 与场景选中档位部署；走内置路径的模板还会随版本升级分发到所有已安装 server。

**前置条件**：

- 一条已验证可启动、API 能应答的部署配置。手写 `model.yaml` 容易漏字段，建议先按[把部署另存为推理模板](save-deployment-as-template.md)导出再改。
- 导入、克隆、官方包上传、删除都是管理员操作；预检、查询、导出 YAML 不要求管理员。
- 内置路径还需要仓库写权限、Go 构建环境，以及能通过构建期门禁的镜像与权重来源。

## 先决定加到哪里

| 路径 | 落到哪里 | 影响范围 | 改代码 | 生效时机 |
|---|---|---|---|---|
| [一、导入到当前集群](#一导入到当前集群user-来源) | `source=user` | 仅当前 server | 否 | 导入后立即 |
| [二、随版本加入内置目录](#二随版本加入内置目录upstream-来源) | `source=upstream` | 所有升级到该版本的安装 | 是（改目录包，不改 Go 代码） | 新版本 server 启动后 |
| [三、在线更新官方目录](#三不重新发版更新官方目录) | `source=upstream` | 当前 server | 否 | 上传或同步后立即 |

三条路径的产物都是同样的 `model.yaml` 结构，区别只在投放方式与生效范围。字段语法见[推理目录 model.yaml 语法参考](../reference/inference-catalog-spec.md)，包结构见[可执行推理目录包](../reference/inference-catalog-package.md)。

## 一、导入到当前集群（user 来源）

用于自己这条集群复用，或作为贡献内置目录前的验证。导入不会改动内置模板，同名 user 档位默认拒绝覆盖。

**步骤 1：准备 YAML。** 从 `GET /api/v1/inference-templates/yaml` 导出一个已有模板作底稿，或用[另存为模板](save-deployment-as-template.md)导出跑通的配置。`model_id` 中 `/` 前的部分决定控制台的组织分组。缺少字段时，用 `GET /api/v1/inference-templates/schema` 拿 JSON Schema 做自动补全与校验。

**步骤 2：预检。** 把文件原始字节发给 evaluate，它只校验、不写入：

```bash
curl --silent --show-error -X POST \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/yaml" \
  --data-binary @my-model.yaml \
  http://<server>/api/v1/inference-templates/evaluate
```

**检查**：响应 `valid` 为 `true`，`errors` 为空。返回 200 不代表通过——`valid: false` 时按 `errors` 改文件。`warnings` 不阻断导入，但要逐条确认。预检不检查同名冲突（那是导入时由 409 回答的），也不拉取权重大小。

**步骤 3：导入。**

```bash
curl --silent --show-error -X POST \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/yaml" \
  --data-binary @my-model.yaml \
  http://<server>/api/v1/inference-templates/import
```

**检查**：返回 `{models, package_digest}`，`models` 为导入的模型数。控制台也可在「推理模板」页点「导入模板」完成同一动作；同名 user spec 冲突时界面会询问是否覆盖，对应 API 的 `?overwrite=true`。

**步骤 4：验证。** 在「推理模板」页按 `model_id` 找到它，选中档位发起一次部署，确认实例启动且网关能应答——只看到模板行不算验证完成。启动参数与本集群硬件的关系见[部署模型、选卡与解释调度结果](deploy-models.md)。

**带辅助文件时**：README、assets 等文件内容不能用裸 YAML 上传，需打成 tar.gz（Content-Type 用 `application/gzip`），打包方式与路径要求见[可执行推理目录包](../reference/inference-catalog-package.md#tar-包的路径与文件要求)。导入请求体最多 32 MiB，gzip 包压缩后最多 16 MiB、展开后最多 64 MiB。

**覆盖与下线**：覆盖导入只新增或更新，不删除缺项。下线某个 user 档位要显式调用 `DELETE /api/v1/inference-templates/spec?model_id=…&spec=…`；仍有部署引用时删除会被拒绝。字段与错误码见[API 参考：Inference Templates](../reference/api.md#inference-templates推理目录模板)。

## 二、随版本加入内置目录（upstream 来源）

这节是"随版本更新添加"的主路径：模板进入 `go:embed` 的内置目录包，随新版本二进制分发。它需要改仓库文件，但**不改 Go 代码**。

**步骤 1：先在测试集群按路径一跑通。** 未完成实测的配置不要进内置目录——内置模板会发给所有安装，错误的启动参数会在所有集群上失败。

**步骤 2：放入目录包。** 新建 `internal/server/inferencecatalog/seed/catalog/models/<model-id>/model.yaml`，`model_id` 与目录路径一致；`source: upstream`。辅助文件放同级 `assets/`。模板字段较复杂时，可参考同目录已有模型文件与[技术契约说明](../reference/inference-catalog-spec.md)。

**步骤 3：更新 manifest 计数。** 修改 `internal/server/inferencecatalog/seed/catalog/manifest.yaml` 的 `models` 与 `specs`：前者是包内 `model.yaml` 文件数，后者是这些文件声明的 spec 总数（含当前 build 读不懂的 spec）。计数与实际不符会在加载时直接报错，不属于可忽略的提示。

**步骤 4：本地校验。** 在仓库根目录执行：

```bash
go test ./internal/server/inferencecatalog/seed/...
```

**检查**：全部通过。这组测试同时覆盖目录结构、字段约束、模型间组件引用与资产完整性。仓库根目录的 `go test ./...` 也包含 seed 包；这里指定路径便于定向检查，提交前仍须执行仓库规定的 Makefile 检查。

**步骤 5：过构建期门禁。** 内置镜像有三个额外约束，均由 seed 包测试检查，提交前单独确认：

```bash
go test ./internal/server/inferencecatalog/seed \
  -run 'TestBuiltinTemplateRunnerImagesFollowTheTagGrammar|TestBuiltinTemplateImagesArePubliclyPullable'
```

- 使用 `aiseed/aiseed-runner:` 镜像的新 tag 必须符合 `build/runner-images/tag-grammar.txt` 的文法。`build/runner-images/matrix.yaml` 的 `legacy_tags` 仅保留已有历史 tag 的兼容声明，预算只减不增，不得为新 tag 添加例外。
- `image` 和全部 `image_sources` 不得指向 `registry.zstack.ai` 等私有 registry；必须是无需内网即可拉取的公网副本。
- 使用 runner 镜像的模板必须能在内嵌镜像目录解析到对应行，且该行未 deprecated、enabled；其他 aiseed 镜像必须声明 `image_sources`。

**步骤 6：确认版本号会变化。** 内置目录只在 server build 与上次灌库记录不同时重新对账：判断依据是 `version.String()`（`internal/server/app/image_catalog.go` 的 `EmbeddedCatalogsDue`），不是 manifest 的 `published_at`。因此**只改目录文件、不发布新构建，老安装不会拿到新模板**；同一版本的重构建因 Commit/BuildDate 变化也会触发灌库，但这不是可控的发布方式。

**步骤 7：随发布通道分发。** 按[发布指南](../dev/release.md#版本号)为改动分配版本号（正式版 `vYY.M.PATCH`），在 `docs/releases/vYY.M.PATCH.md` 的"新增"里记下本次模板，并在 `docs/releases/README.md` 版本列表顶部加行——打 tag 前这两处缺一，发布打包会失败。发布索引里目录包位于 `catalog/templates/<sha256>.tar.gz`，详见[发布通道](../dev/release.md#发布通道)。

**步骤 8：升级后验证。** 把一台测试 server 升到该版本，确认：启动日志显示灌库发生；「推理模板」页能按 `model_id` 找到新档位；选中后部署成功且 API 可答。

### 每次版本更新的添加清单

随版本迭代新增模板时，逐项核对：

- [ ] 模板已在测试集群实测通过，证据（GPU、驱动、镜像、引擎、请求结果）已留存
- [ ] `models/<model-id>/model.yaml` 落位，`source: upstream`，`model_id` 与路径一致
- [ ] `manifest.yaml` 的 `models` / `specs` 计数与实际一致
- [ ] `go test ./internal/server/inferencecatalog/seed/...` 通过
- [ ] runner tag 文法、公网可拉取、镜像目录解析三项门禁通过
- [ ] 版本号变化已确认，改动纳入新构建而非只改文件
- [ ] 发布说明的"新增"与版本列表行已补
- [ ] 升级后的 server 上完成一次部署验证

## 三、不重新发版更新官方目录

用于向已安装的 server 推送 upstream 更新，不升级二进制。控制台在「设置 → 版本与更新」上传目录包，对应 `POST /api/v1/inference-templates/official`（管理员）；能访问发布通道的 server 也可用 `POST /api/v1/inference-templates/sync` 拉取。

这条路径替换 upstream 档位，**不动 user 档位**。旧 server 按[容错读取规则](../reference/inference-catalog-package.md#官方目录包里读不懂的内容)跳过读不懂的模型或 spec，并在响应的 `skipped` 中列出原因；已导入过的旧条目保持原样可部署。升级 server 后再更新一次即可读全。

## 常见失败处理

| 现象 | 原因与处理 |
|---|---|
| `manifest says N models/M specs, package contains …` | manifest 计数与实际不符，按[步骤 3](#二随版本加入内置目录upstream-来源)重数 |
| evaluate `valid: false` | 按 `errors` 改字段；未知字段用 schema 核对，不要用旧字段名 |
| import 返回同名冲突 | 确认要覆盖后加 `?overwrite=true`，或改名后再导入 |
| `CATALOG_PACKAGE_REQUIRED_FOR_FILES` | 裸 YAML 引用了本地文件，改打 tar.gz 上传 |
| runner tag 文法测试失败 | 按 `build/runner-images/tag-grammar.txt` 修正新 tag；历史兼容清单不能用于豁免新 tag |
| 公网可拉取测试失败 | 换用 Docker Hub / quay.io / SWR 等公网副本并写进 `image_sources` |
| 发了新版本但看不到模板 | 确认构建版本号确实变化、目录已随该构建打包；检查启动日志的灌库记录 |
| 官方包更新后部分模板缺失 | 查看 `skipped` 列表，通常是旧 server 读不懂新字段，升级 server 后再同步 |

## 参考

- [推理目录 model.yaml 语法参考](../reference/inference-catalog-spec.md)
- [可执行推理目录包](../reference/inference-catalog-package.md)（包结构、导入覆盖规则、容错读取）
- [API 参考：Inference Templates](../reference/api.md#inference-templates推理目录模板)
- [发布指南](../dev/release.md)
- [ADR 0040：签名多源分发](../adr/0040-signed-multi-source-distribution.md)
- [ADR 0011：档位按来源隔离身份](../adr/0011-inference-spec-source-identity.md)
