# Go API 契约状态摘要

节点同目录重名的 HTTP 409 响应增量提供可选 `reason=NODE_NAME_CONFLICT`。旧状态码、业务码、原始诊断、数据和请求 ID 保持既有契约。锁定可继续使用 `LIBRARY_LOCKED`。见 [国际化错误契约](../architecture/internationalization.md#2-api-错误与新旧客户端)。

资料库目录提供只读 `GET /api/v1/libraries/:libraryId/tree-revision`。目录结构与库标签分别返回版本，支持客户端发现其他设备或 CLI 已提交的变更。见[节点元数据查询契约](../architecture/node-metadata-query.md#已打开目录的变更检测)。

`metadata/query` 支持可选的 `includeCovers`，按页返回内置目录的图片节点 ID 供标签网格按需读取封面。见 [节点元数据查询契约](../architecture/node-metadata-query.md)。

资料库摘要带 `accessLocked`。服务端通过按库签发的短时设备授权保护内容，并保留所有者查询锁定摘要的能力。`access-lock/challenge` 接受 `cli-session`，验证通过后签发可撤销的三十分钟固定期限授权。见 [资料库访问锁](../architecture/library-access-lock.md)。

节点 `PUT /api/v1/nodes/:nodeId` 已增加可选 `libraryId / expectedUpdatedAt / requireDirectory` 条件，并在行锁事务内校验最终资源配置；`metadata/query` 返回 `builtInType/archiveMode`。旧字段必填规则与成功响应保持兼容，CLI 对应 `fs configure` 可选条件。见 [节点元数据契约](../architecture/node-metadata-contract.md)。

新增 GET/PATCH `/api/v1/nodes/:nodeId/tags`：正式标签关系读取与原子增删，支持 dryRun，见 [节点标签增量契约](../architecture/node-tag-delta.md)。

文件标签与内容标签共用现有资料库定义和节点关系。词表与节点读接口支持 `usage`，词表支持七色预设按需创建与预设筛选。新增 `GET /api/v1/nodes/file-labels` 批量返回同库节点的文件标签色点，每个节点按最近绑定顺序排列。CLI 对应 `of tag ls/create/badges` 和 `of fs tags`。详见 [资料库标签](../architecture/library-tags.md)。

新增条件文本保存 `PUT /api/v1/nodes/:nodeId/content/conditional`，CLI 对应 `of fs write`。详见 [文件内容条件写入](../architecture/conditional-file-write.md)。

新增只读 `POST /api/v1/nodes/metadata/query`，支持根目录、单节点、分页子节点与子树搜索；CLI 对应 `of fs browse`。不改变现有节点 API，不访问 MinIO 或修复根节点。详见 [节点元数据查询契约](../architecture/node-metadata-query.md)。本机真实 PostgreSQL 目录分页、子树搜索及路径解析已验收，云端镜像未发布。

更新时间：2026-08-24
状态：Go API 当前契约已收口，持续维护

## 1. 当前结论

后续新增或修改接口时，必须以当前 Go API 契约为准。

Go 后端当前 `/api/v1` 接口功能已覆盖核心业务，并包含 Go 侧扩展能力。

| 指标 | 数量 | 说明 |
|---|---:|---|
| `/api/v1` 接口总数 | 60 | 以当前路由注册为准 |
| 功能实现 | 60/60 | 含兼容 no-op 1 个 |
| 日志 P1 接入 | 60/60 | 详见 API 与日志归档摘要 |
| CLI 主要写链路 | 已覆盖 | 详见 CLI 进度台账 |

## 2. 保留契约

后续修改已存在接口时，必须保持：

- `Method + Path` 不随意变化。
- query/body 字段名、大小写、默认行为保持一致。
- 响应外壳保持 `code/message/data/request_id`。
- 关键错误语义保持一致，尤其是 `401/403/404/409`。
- 前端可感知的分页、排序、权限、状态流转语义不漂移。
- 写接口的 `dry-run` 语义不漂移。

内部实现可以继续演进，包括数据模型、SQL 写法、事务实现和存储 provider，但不能破坏对外契约。

## 3. 当前覆盖范围

| 模块 | 当前能力 |
|---|---|
| Auth | login/status/logout |
| User | me、公开用户、注册、更新、密码、头像、用户名可用性、跨设备偏好 |
| Library | scroll/get/create/update/delete。摘要使用 `GET /api/v1/libraries/:libraryId`，CLI 对应 `of lib get`。 |
| Node | 创建、查询、树关系、路径、移动、重命名、回收站、归档批量能力 |
| File/Directory | 上传、链接、批量链接 |
| Tag | 类型、列表、创建、更新、删除；标签定义支持 `scope / dimension / resourceKind` 多维字段 |
| Browser | 文件映射、书签树、匹配、导入、创建、更新、移动、删除 |
| Storage Migration | 入队 / 列表 / 详情 / 取消 / 子项 / 存储分布 |
| Resource Monitor | 当前用户资料库范围的物理存储分布快照和只读资源探针 |
| Health | 服务健康检查 |

## 4. Go 扩展能力

Go 当前能力包含以下扩展能力，后续应按 Go 自身契约维护：

- `GET /api/v1/health`
- 用户偏好同步：
  - `GET /api/v1/user/me/preferences`：返回当前用户全部偏好，没有记录时返回空数组。
  - `GET /api/v1/user/me/preferences/:namespace`：读取单命名空间偏好，不存在时返回 `404`。
  - `PUT /api/v1/user/me/preferences/:namespace`：按 `expectedRevision` 创建或完整替换单命名空间；版本冲突返回 `409`，支持 `dryRun=true`。
  - 偏好按 `user_id + namespace` 存入 `user_preferences`，详细契约见 `docs/architecture/user-preferences.md`。
- `GET /api/v1/libraries/:libraryId/storage-orphans/image` 与 `GET /api/v1/libraries/:libraryId/storage-orphans/file` 向所有者导出一份未关联的小文件，见[导出契约](../architecture/resource-monitor-console.md#36-导出一个未关联对象)。
- `POST /api/v1/libraries/:libraryId/storage-orphans/attach` 允许所有者在本库创建顶层目录并关联未挂载对象，支持 dry-run。见[挂载契约](../architecture/resource-monitor-console.md#37-挂载未关联对象)。
- `POST /api/v1/libraries/:libraryId/storage-orphans/cleanup-mounted` 以目录为范围分开处理数据库引用与指定存储上的原件。见[清理契约](../architecture/resource-monitor-console.md#38-清理已挂载的核对目录)。
- `GET /api/v1/libraries/:libraryId/overview` 按仓库内容读权限返回桶用量、可见文件数与连通性，口径见[资源监测契约](../architecture/resource-monitor-console.md#35-单库概览)。
- `GET /api/v1/resource-monitor/snapshot`
  - 返回当前 actor 拥有资料库范围内的资源分布快照；支持可选 `libraryId` 查询参数收敛到指定资料库。
  - `summary` 包含 `providerCount / bucketCount / objectCount / fileRefCount / physicalBytes / visible* / recycle* / orphan* / unmatchedCount / legacyProviderCount`。
  - `storage` 按 provider / bucket 聚合，包含 `provider / sourceProvider / providerType / providerLabel / endpoint / bucket / isDefault / isLegacyProvider / objectCount / fileRefCount / physicalBytes / visible* / recycle* / orphan* / percent / matchedConfig`。
  - `distributionError` 表示资源分布统计失败时的脱敏错误摘要；失败时接口仍返回 partial snapshot 和探针结果。
  - `probeSummary` 和 `probes` 返回对象存储、Postgres、Redis 的只读探针状态、耗时和错误摘要。
  - 当前接口只读；对象存储探针只检查 bucket 可访问性，不创建对象、不清理数据。
- `GET /api/v1/resource-monitor/distribution`
  - 返回资源分布字段；支持可选 `libraryId`，范围语义与 snapshot 一致。
- `GET /api/v1/resource-monitor/breakdown`
  - 返回资源细分仪表盘字段；支持可选 `libraryId`，范围语义与 distribution 一致。
  - `summary / libraries / categories / statuses / anomalies` 分别表示总览、资料库排行、归档分类、资源状态和只读诊断摘要。
  - 同时区分 `physicalBytes` 物理去重容量和 `referencedBytes` 引用展开容量。
- `GET /api/v1/resource-monitor/dashboard`
  - 返回资源监测 V2 仪表盘字段；支持可选 `libraryId`，范围语义与 breakdown 一致。
  - `fileTypes` 表示基础文件类型分布，`collections` 表示业务集合类型分布，`collectionFileTypeMatrix` 表示业务集合 x 基础文件类型交叉统计。
  - 当前作为并行 V2 接口提供，不替换旧 `/breakdown`；它不执行探针，探针仍由 `/probes` 独立返回。
- `GET /api/v1/resource-monitor/probes`
  - 返回对象存储、Postgres、Redis 的只读探针字段；供前端和分布统计并行加载。
- `POST /api/v1/resource-monitor/samples`
  - 显式写入一条资源监测历史采样；支持可选 `libraryId` 查询参数，范围语义与 snapshot 一致。
  - 带 `libraryId` 时会先校验资料库归属；不属于当前 actor 时返回 not found 且不写入空样本。
  - 支持 `dryRun=true` 返回样本预览但不持久化。
  - 样本 summary 字段用于后续趋势查询，完整快照保存到 `resource_monitor_samples.snapshot_json`。
  - 当前不启动后台定时采样，不自动告警。
- `GET /api/v1/directory/link`、`POST /api/v1/directory/links/batch`
  - 继续返回临时 URL 字符串或 `{nodeId,url}` 列表。文件节点链接由 API 签发并指向同源正文端点。
  - `GET|HEAD /api/v1/directory/content?token=…` 支持 Range、ETag 与条件读取。正文请求复核资料库的访问权限和锁定版本。已开始的正文流定期复核权限，重锁后终止。凭证按过期时间和服务进程生命周期生效，正文和链接响应禁止缓存。
  - 旧 `/files/link` 和 `/files/upload` 保留公用对象能力，阻止资料库命名空间及已登记的资料库对象键。
  - 用户头像仅为该用户头像命名空间中且未登记到资料库的对象签名及清理。历史外部头像 URL 继续作为普通数据返回。
- `GET /api/v1/nodes/:nodeId/library/:libraryId/thumbnail`
  - 以资料库读权限访问缩略图。默认 `variant=grid` 返回 320 × 320 px 方图，`variant=cover` 保留图片比例、最长边限制为 640 px，且成功响应带 `X-Thumbnail-Variant: cover`。响应为 JPEG 或 PNG 二进制，错误沿用 JSON 响应壳。
  - 按节点、当前对象版本及缩略图规格合并生成，跨客户端复用同一后端进程的有界缓存。支持格式、状态与预算见[图集和归档缩略图契约](../architecture/gallery-thumbnail-contract.md)。
- `PUT /api/v1/nodes/:nodeId/content`
  - 按节点 ID 原地替换文件内容，请求体使用 `libraryId`、`content`、可选 `contentType` 和 `storageProvider`。
  - 后端生成新对象并更新 `storage_objects` / `node_files`，保留节点 ID、目录位置和文件名不变。
  - `storageProvider` 只在文件节点尚未绑定对象存储时生效，用于右键新建文件这类首次写入场景；已有存储绑定的文件保存时继续沿用原 provider。
  - 若文件节点来自右键新建、尚未绑定 `node_files` / `storage_objects`，首次写入会初始化空文件对象，之后可正常获取预签名链接。
  - 支持 `dryRun` 查询参数，dry-run 只做校验，不写对象存储和数据库。
- `PATCH /api/v1/nodes/move/batch`
  - 普通和归档目录可作目标。跨库时提交可选 `targetLibraryId`，要求两库写权限，同事务转移整棵子树。重名和超出选择范围的存储或封面引用会阻止移动。见[跨仓库移动](../architecture/node-cross-library-move.md)。
- `GET /api/v1/nodes/recycle/library/:libraryId`
  - 返回回收站顶层条目，文件条目会包含物理存储摘要：`storageProvider`、`storageProviderType`、`storageProviderLabel`、`storageEndpoint`、`storageBucket`、`storageKey`。
  - 目录条目会聚合子树文件的 `storageLocations`，每个位置包含 provider / bucket / endpoint 和文件数量，用于前端展示资源目录实际占用的物理存储。
- `GET /api/v1/nodes/:nodeId/archive/cards`
  - 当前支持 `COMIC` / `ASMR` / `VIDEO` / `AUDIO` 归档卡片查询
  - `COMIC` 当前返回归档目录下的直属漫画单元：直属 `built_in_type=COMIC` 且 `archive_mode=false` 的目录返回为普通漫画卡片，直属 `built_in_type=COMIC` 且 `archive_mode=true` 的子归档返回为 `cardKind=collection` 合集卡片；该规则只看亲子关系，不递归展开孙级，并且 `offset / limit` 在数据库层分页
  - `VIDEO` 返回第一代视频单元。直属 `built_in_type=VIDEO` 且 `archive_mode=false` 的目录用内部第一条视频作为 `mediaNodeId`，第一张图片作为 `coverNodeId`。字幕数量由 `subtitleCount` 返回，兼容历史直属视频文件，有效视频单元在数据库层分页。 `durationSeconds` 优先使用媒体固有时长，缺失时可先展示同一视频的已保存播放器时长，异步 `ffprobe` 继续补齐固有时长。
  - `VIDEO` 普通卡片可返回 `resumePositionSeconds`，从同一媒体节点已保存的进度投影，使用与播放器一致的续播阈值。`playbackProgressUpdatedAt` 提供该记录的有效时间戳，便于比较快照新旧。详见[节点元数据契约](../architecture/node-metadata-contract.md)。
  - `VIDEO` 也会返回直属 `built_in_type=VIDEO` 且 `archive_mode=true` 的子归档目录，`cardKind=collection`，用于前端展示“合集”卡片；该规则只看亲子关系，不递归展开孙级；合集封面同样支持 `coverNodeId` 和第一代图片文件探测
  - `AUDIO` 当前返回归档目录下的歌曲单元：优先支持直属 `built_in_type=AUDIO` 且 `archive_mode=false` 的目录，目录内第一个音频文件作为 `mediaNodeId`，第一个图片文件作为 `coverNodeId`，字幕 / 歌词文件通过 `subtitleCount` 计数，媒体时长通过 `durationSeconds` 返回；历史直属音频媒体文件仍兼容返回且不要求设置内置类型；直属 `AUDIO + archive_mode=true` 子归档不会作为上级合集卡片返回；有效歌曲单元的 `offset / limit` 在数据库层分页。缺失时长由异步 `ffprobe` warmup 补写。
- `PATCH /api/v1/nodes/:nodeId/archive/built-in-type/batch-set`
- Browser file mapping 与 browser bookmark 相关接口
- 直传 MinIO 流程（已替代旧 proxy 整传 / 分片整传 / 进度轮询）：
  - `POST /api/v1/upload/init`：创建会话，返回 `uploadId / storageKey / mode(single|multipart) / partSize / totalParts / expiresAt`。`fileSize ≤ 16 MiB` 走 single；否则 multipart，partSize=16 MiB。`storageKey = libraries/{libraryId}/{uuid}.{ext}` 由后端生成，客户端不可写。可选 `strictParent=true` 仅用于要求固定目标目录的受控主进程上传；普通客户端省略并保持兼容。
  - `POST /api/v1/upload/parts/sign`：颁发分片预签名 PUT URL（默认 1h），顺手刷新会话 lease 至 `now + 24h`（隐式续约）。
  - `GET /api/v1/upload/parts?uploadId=...`：透传 MinIO ListParts 返回 `partNumber / etag / size`，断点续传支持，顺手刷 lease。
  - `POST /api/v1/upload/:uploadId/renew`：心跳续约，仅刷 lease 不签 URL。
  - `POST /api/v1/upload/complete`：接收可选 `clientOperationId`；multipart 调 CompleteMultipartUpload，single 校验对象存在；node 与完成回执在同一个 PostgreSQL 事务内提交，支持 `conflictPolicy=error|auto_rename|replace`，重复 operation 重放同一 node。
  - `GET /api/v1/upload/complete/status?clientOperationId=...`：当前返回 `unknown / committed`；committed 同时返回提交时 node。未命中、其他 actor、过期或 pending 均为 unknown，pending 不能证明在途 complete 最终未提交。命中当前 actor 的 session 后重新校验 library read 权限，撤销返回 403；兼容类型保留 uncommitted，但当前后端不从 pending 产生该值。
  - `strictParent=true` 会持久化到 `upload_sessions.strict_parent`，仅用于受控 Agent 产物固定目标目录；init 及 complete 均要求同库目录存在，禁止缺失时回退资料库根目录。迁移见 `docs/schema/2026-09-22-upload-strict-parent.sql`，普通上传省略该字段保持兼容。
  - `DELETE /api/v1/upload/:uploadId`：MinIO AbortMultipartUpload + 删 session 行。
  - 鉴权语义：actor 与 session.actor 不一致 / session 不存在统一返回 `404`（防 uploadId 枚举）；lease 过期返回 `410 Gone`。
  - 双层 TTL：DB lease（24h，可续）与 presigned URL 签名（1h，不可改）解耦；URL 过期可重新 sign 而无需重新 init。
  - 完成回执保留 7 天；complete、abort 与 janitor 通过数据库 operation 认领互斥，避免临界过期或响应丢失时误删已提交对象。
  - 客户端覆盖：Electron 主进程 `http:upload:presigned-put` 走 `https.request` 流式 PUT；CLI `of upload file` 走 Go `http.Client` 直传，复用同一套后端流程。
- 存储迁移（migration）：把节点子树下的 `storage_objects` 物理对象从一个 provider 搬到另一个 provider，节点元数据保持不变。
  - `POST /api/v1/migration/tasks`：入队迁移任务，请求体 `{libraryId, rootNodeId, targetProvider}`；支持 `?dryRun=true` 仅返回 `{plannedObjects, plannedBytes, targetProvider, targetBucket, storageObjectIds}` 不落库。
  - `POST /api/v1/migration/tasks/batch` 接受 `{libraryId, rootNodeIds, targetProvider}`。各起点下的共享物理对象只入队一次，事务内创建有待迁移对象的普通任务。响应为 `{tasks, plannedObjects, plannedBytes}`，支持 `?dryRun=true`。
  - `GET /api/v1/migration/tasks?libraryId=&status=&limit=`：列举任务（actor 维度）；`status` 支持逗号分隔。
  - `GET /api/v1/migration/tasks/:id`：单任务详情。
  - `POST /api/v1/migration/tasks/:id/cancel`：取消任务（运行中保留已完成项，pending 子项被 worker 抢到时立刻 skipped）；支持 `?dryRun=true` 仅校验。
  - `GET /api/v1/migration/tasks/:id/items`：子项列表（调试用）。
  - `GET /api/v1/libraries/:libraryId/storage-distribution?nodeId=N`：默认按 provider 统计子树内去重后的存储对象数与字节数，供迁移使用。节点属性通过 `groupBy=bucket` 读取所有层级的子文件夹数和逻辑文件分桶统计，详见[存储分布契约](../architecture/storage-migration-design.md#节点的存储分布)。
  - 鉴权语义：actor 与任务 actor 不一致 / 任务不存在统一 `404`（防 task_id 枚举）；已终态任务再取消返回 `409`。
  - 数据库迁移脚本：`docs/schema/2026-05-09-migration-tasks.sql`；设计详见 `docs/architecture/storage-migration-design.md`。
- CLI `of` 命令域及其 `--json`、`--dry-run` 契约
- 节点创建与目录上传支持可选 `conflictPolicy`：
  - “同名”按用户可见名称判断：目录为 `name`，文件为 `name.ext`（无后缀文件仍为 `name`）。因此同一目录允许 `demo.txt` 与 `demo.md` 共存，但不允许两个 `demo.txt`。
  - 默认或 `error`：同一目录下可见名称重复时返回 `409`，message 为“同一目录下已存在同名节点”。
  - `auto_rename`：系统插入场景可让后端自动追加序号，规则为 `name`、`name (1)`、`name (2)`；文件扩展名单独保存，序号只追加到文件名主体，并只针对同一可见文件名冲突生效。
  - `replace`：同名同后缀文件已存在时，替换其存储内容（更新 `storage_objects` 和 `node_files`），保留原节点 ID 不变；若未找到同名同后缀文件则回退为新建。用于兼容旧上传替换链路；文档编辑器保存优先使用 `PUT /api/v1/nodes/:nodeId/content`。
  - 手动重命名和移动仍保持可见名称重复即 `409`，不自动改名。
  - 数据库唯一索引也必须按同一可见名称语义维护，不能只用 `name` 判断文件节点冲突；迁移脚本见 `docs/schema/2026-05-03-node-visible-name-and-storage-provider.sql`。
- `GET /api/v1/nodes/:nodeId`
  - 节点详情返回 `createdAt` 和 `updatedAt`，直接映射 `nodes.created_at / updated_at`，供客户端展示创建与最后修改时间。
  - 文件节点详情会返回物理存储位置：`storageProvider`、`storageProviderType`、`storageProviderLabel`、`storageEndpoint`、`storageBucket`、`storageKey`。
  - `storageProvider` 持久化 provider 别名（例如 `local-minio`、`win-minio`），用于区分同为 MinIO 的不同机器或不同桶，也用于后续 S3 / OSS 等多存储位置的无感切换；历史类型值（如 `MINIO`）仅保留兼容读取能力。
  - `storageEndpoint` 来自当前 `configs/storage.yaml` 快照，不在数据库中重复持久化；密钥不通过节点详情接口返回。
  - 若历史 `storage_objects.provider` 存的是标准类型值，必须先人工确认该类型只对应一个真实 provider 后再显式迁移到 alias；服务启动过程不会自动把历史类型值改写为默认 alias，避免误指向错误对象存储。
- Tag 多维基座：
  - `GET /api/v1/tags` 新增可选过滤 `scope / dimension / resourceKind`，原 `type` 过滤保持兼容。
  - `POST /api/v1/tags` 与 `PUT /api/v1/tags/:tagId` 可接收 `scope / dimension / resourceKind / targetKinds`，响应同样返回这些字段。
  - `PUT /api/v1/tags/:tagId` 未携带 `targetKinds` 时保留原绑定策略；携带时才替换可贴对象策略。
  - `FILE_TAB` 会归为 `scope=ui`，资源标签默认 `scope=resource`、`dimension=custom`，常见资源类型会由旧 `type` 推导。
  - `tag_target_kinds / tag_bind_policies / node_resource_targets` 已作为标签可贴对象基座；节点写入 `tagIds` 时会校验标签策略与节点资源语义是否匹配。
  - `POST /api/v1/nodes/search` 的 `tagIds / tagMatchMode` 契约不变，但实现以 `node_tag_rel` 为准；`nodes.view_meta.tagIds` 仅作为兼容输入并在节点更新时同步关系表。
  - 数据库迁移脚本见 `docs/schema/2026-05-06-tag-foundation.sql` 与 `docs/schema/2026-05-07-tag-target-policies.sql`，长期规则见 `docs/architecture/tag-foundation.md`。

## 5. 建议持续回归

以下场景更容易出现边界差异，后续改动时优先补回归：

1. `nodes/search`：空 keyword、ANY/ALL、limit 截断。
2. Node 移动与排序：beforeNode 自指 no-op、间隔排序重排。
3. Node root 自修复：坏父引用回根。
4. User avatar：MIME/扩展名校验、预签名链接时效。
5. Tag owner/global 查询与唯一性冲突。
6. Browser bookmark import：结构化导入、排序、dry-run 输出。

## 6. 维护规则

出现以下情况必须更新本文档：

- `/api/v1` 接口数量发生变化。
- 对外请求或响应契约发生变化。
- CLI 新增可操作能力，需要同步说明 API 覆盖关系。
- 新增跨模块回归风险，需要纳入持续回归清单。

## 内部节点复制补充（2026-09-10）

`POST /api/v1/nodes/:nodeId/copy` 支持同库和跨库文件、显式递归目录、独立对象、`error|auto_rename` 及完整 dry-run。可选 `targetLibraryId` 指定目标库，复制前验证源库和目标库的访问权限。请求、响应及提交不明处理见 [复制契约](../architecture/node-copy-contract.md)。

复制请求可携带 `operationId` 登记可核对的后台任务，读取 `GET /api/v1/copy-tasks` 或 `/copy-tasks/:operationId` 获得实际传输进度与同事务回执。

## 条件批量改名补充（2026-09-22）

新增 `POST /api/v1/nodes/rename/batch/conditional` 与 `GET /api/v1/nodes/rename/batch/status`；同库最多 50 个普通文件，严格旧值条件、原子提交、dry-run、operation ID 持久回执，CLI 同步 `fs rename-batch/rename-status`。需先执行回执表与可见名称唯一索引迁移；详见 [条件批量改名契约](../architecture/node-conditional-rename.md)。
