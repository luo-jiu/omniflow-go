# 节点元数据契约

更新时间：2026-05-08

适用范围：`nodes.view_meta`、归档卡片接口、漫画 / 视频 / ASMR 等 viewer 读写节点状态和文件固有元数据的后端实现。

## 1. 概述

OmniFlow 当前还没有独立的 `node_metadata` 表，节点扩展数据统一暂存在 `nodes.view_meta` JSONB 中。为了避免不同 viewer 各自发明 key，后续必须按“文件固有元数据”和“视图状态”分层管理。

当前约定：

- 文件固有元数据写入 `__omniflowNodeMetadataV1`
- viewer 状态继续写入 `__omniflowViewerStateV1`
- 业务标签的正式关系表是 `node_tag_rel`；旧顶层字段 `tagIds` 只作为兼容投影。普通节点更新忽略传入的 tagIds 并保留当前投影，主动增删必须使用节点标签 PATCH 接口

## 2. 背景

视频时长、音频时长、图片尺寸、页数、编码信息等数据不应该由前端页面反复读取媒体文件得到。它们通常在入库、扫描、归档卡片 warmup 或后台任务中由后端提取，随后作为稳定字段提供给前端。

漫画阅读位置、视频播放位置、归档滚动位置这类数据会随用户操作频繁变化，属于 viewer 状态，不属于文件固有元数据。

## 3. 核心概念

### 3.1 文件固有元数据

文件固有元数据描述文件本身，一般不随用户观看行为变化。当前稳定命名空间：

```json
{
  "__omniflowNodeMetadataV1": {
    "media": {
      "durationSeconds": 123.456,
      "source": "ffprobe",
      "probedAt": "2026-05-05T12:00:00Z"
    }
  }
}
```

规则：

- `durationSeconds` 使用秒，允许小数
- `source` 记录提取来源，当前视频和音频归档 warmup 使用 `ffprobe`
- `probedAt` 使用 UTC RFC3339 / RFC3339Nano
- 后续图片尺寸、音视频 codec、页数等都应先进入该命名空间，再考虑是否拆到专表

### 3.2 视图状态

视图状态描述用户如何看这个文件，可能频繁更新。当前稳定命名空间：

```json
{
  "__omniflowViewerStateV1": {
    "comicReader": {},
    "videoPlayer": {},
    "comicArchiveReader": {},
    "asmrArchiveReader": {}
  }
}
```

规则：

- 阅读位置、播放位置、归档滚动位置写在 viewer state 下
- 不能把文件时长、图片宽高、页数这类固有信息写进 viewer state
- 清理 legacy key 前必须先确认历史数据迁移

## 4. 契约

### 4.1 `GET /api/v1/nodes/:nodeId/archive/cards`

`builtInType=VIDEO` 卡片会返回：

- `cardKind`：卡片类型，`media` 表示普通视频单元，`collection` 表示直属子视频归档合集
- `mediaNodeId`：真正的视频文件节点
- `coverNodeId`：封面文件节点
- `subtitleCount`：伴随字幕数量
- `durationSeconds` 优先读取媒体节点的 `__omniflowNodeMetadataV1.media.durationSeconds`。普通视频缺少固有时长时，可以用同一媒体节点已有的有限正数 `videoPlayer.duration` 作为展示值，兼容历史播放器状态键。
- `resumePositionSeconds` 是可选的数字，来自同一媒体节点已保存的 `videoPlayer.currentTime`，兼容历史播放器状态键。与播放器使用相同的续播阈值：已播放至少 2 秒，距保存时长末尾超过 5 秒，且进度低于 98%。位置必须为有限数，保存时长必须为有限正数。无可续播位置时省略。该字段复用当前页已查询的媒体元数据，不增加查询或写入。
- `playbackProgressUpdatedAt` 是同一播放器状态中的有效 RFC3339 时间戳，支持小数秒。归零或接近片尾的进度仍返回有效时间戳，供前端比较快照新旧。
- `offset / limit` 必须在数据库层对有效视频单元分页，封面探测、字幕计数和媒体节点识别只面向当前页卡片

当 `cardKind=collection` 时，卡片本身是 `built_in_type=VIDEO` 且 `archive_mode=1` 的直属子目录：

- 只识别当前归档目录的第一代子归档，不在后端递归展开更深层级
- 不返回 `mediaNodeId` / `durationSeconds` / `resumePositionSeconds` / `playbackProgressUpdatedAt`
- 封面规则与普通视频单元一致：优先读取 `view_meta.coverNodeId`，缺失时探测合集目录第一代图片文件作为 `coverNodeId`
- 前端应把它作为“合集”入口展示，双击后继续请求该子归档的 `archive/cards`

`builtInType=COMIC` 卡片会返回：

- 直属 `built_in_type=COMIC` 且 `archive_mode=false` 的目录，`cardKind=media`，表示普通漫画作品
- 直属 `built_in_type=COMIC` 且 `archive_mode=true` 的子归档目录，`cardKind=collection`，表示漫画合集 / 系列入口
- 该接口只识别当前归档目录的第一代子节点，不在后端递归展开更深层级
- `offset / limit` 必须在数据库层对直属子节点分页，封面探测和链接解析只面向当前页卡片
- `cardKind=collection` 不返回 `mediaNodeId` / `durationSeconds`
- 封面规则仍优先读取 `view_meta.coverNodeId`，缺失时探测该目录第一代图片文件作为 `coverNodeId`
- 前端打开 `collection` 卡片时应继续请求该子归档的 `archive/cards`，而不是把子孙漫画铺平到当前页

如果时长缺失，后端会在归档卡片返回后调度 best-effort warmup，不阻塞本次列表响应：

- 每次请求最多处理 6 个缺失项
- 需要可用的 `ffprobe`，可通过 `OMNIFLOW_FFPROBE_PATH` 指定
- 单个探测超时为 4 秒
- 探测成功后写回媒体节点 `view_meta`
- 探测失败不影响卡片列表返回。普通视频可以先展示已保存的播放器时长，同时继续异步探测固有时长。

音频与视频时长探测在数据库事务外执行。探测完成后，短事务锁定媒体节点，基于此时的最新 `view_meta` 合并时长，保留并发更新的标签、播放位置与其他字段；其他请求已经补齐时长时不覆盖其结果。探测期间节点被删除则放弃此次补写。

`builtInType=AUDIO` 卡片会返回音频归档歌曲单元：

- 直属普通音频文件会作为兼容歌曲单元返回，`mediaNodeId` 等于文件节点自身。
- 直属 `built_in_type=AUDIO` 且 `archive_mode=false` 的目录会作为歌曲文件夹返回；目录内第一个音频文件作为 `mediaNodeId`，第一个图片文件作为 `coverNodeId`，字幕 / 歌词文件通过 `subtitleCount` 计数。
- 直属 `built_in_type=AUDIO` 且 `archive_mode=true` 的子归档目录不会作为上级归档卡片返回；音频归档不提供视频归档那种 `collection` 合集卡片。
- `offset / limit` 必须在数据库层对有效歌曲单元分页，封面探测、歌词计数和媒体节点识别只面向当前页卡片。
- `durationSeconds` 读取媒体节点已有的 `__omniflowNodeMetadataV1.media.durationSeconds`；缺失时由与视频相同的异步 best-effort `ffprobe` warmup 补写，不阻塞本次列表响应。

### 4.2 `PUT /api/v1/nodes/:nodeId`

该接口仍允许前端整体更新 `viewMeta`，但前端写入时必须保留未知 key，不能覆盖 `__omniflowNodeMetadataV1` 或其它 viewer 状态。

节点类型配置可在同一请求中更新 `builtInType` 与 `archiveMode`，省略的字段保持现值。允许类型为 `DEF / COMIC / ASMR / VIDEO / AUDIO / GALLERY`，大小写统一为大写；空类型沿用现值的历史语义。设置回 `DEF` 自动关闭归档，显式提交 `DEF + archiveMode=1` 返回 `400`。归档只允许非 `DEF` 目录；`AUDIO / VIDEO / GALLERY` 仅允许目录，历史 `COMIC / ASMR` 非归档文件保持兼容。仅更新 `viewMeta` 不重新拒绝已有的历史类型组合。

自动整理或脚本可选传入以下约束，旧调用方无须补字段：

| 字段 | 规则 |
|---|---|
| `libraryId` | 正整数；目标必须是本库未删除节点，不匹配返回 `404` |
| `expectedUpdatedAt` | `metadata/query` 返回的原始 RFC3339 / RFC3339Nano 字符串；保留微秒精度，不通过 JavaScript Date 重新格式化；不匹配返回 `409` |
| `requireDirectory` | `true` 时仅接受目录，否则 `400`；不额外禁止资料库根目录 |

条件检查、最终组合校验、节点更新和兼容标签同步均在同一事务的节点行锁内完成。`dryRun=true` 使用同一链路并回滚；不触发归档封面预热。普通成功响应仍为 `data:null`，dry-run 仍返回既有模式标记。网络或提交错误不能当作已失败未写入，调用方应重新查询节点核对，不自动重放旧条件请求。

CLI `of fs configure` 同步提供 `--library-id`、`--expected-updated-at`、`--require-directory`；内置 Agent 可使用同一 HTTP 契约，不另设绕过权限的更新通道。

## 5. 实现约束

- `transport/http` 不解析元数据 JSON，只负责透传 usecase 结果。
- `usecase` 负责命名空间解析、兼容旧 key、best-effort warmup 和审计/日志。
- `repository` 只负责读写 `view_meta`、节点和对象存储定位，不理解 viewer 语义。
- 读接口里的 warmup 只能作为异步补偿机制，不能阻塞列表主流程，也不能让主流程依赖它成功。
- 后续如果元数据规模变大，应新增专表或后台任务，不继续把复杂扫描逻辑堆在同步列表接口里。

## 6. 验证方式

- 单元测试覆盖 `__omniflowNodeMetadataV1.media.durationSeconds` 的解析与写回。
- 视频归档卡片接口验证已有 duration 时直接返回。
- 视频归档续播字段验证现代与历史状态、有效进度、片尾阈值与无进度时的省略行为。
- 本地有 `ffprobe` 时，可手工验证缺失 duration 的视频卡片在首次读取后写回 `view_meta`，再次读取直接返回 `durationSeconds`。
- 本地无 `ffprobe` 时接口仍正常返回。缺少固有时长的普通视频在保存过有效的播放器时长后仍可显示 `durationSeconds`。

## 7. 后续维护

出现以下任一变化时必须更新本文档：

- 新增节点元数据 key 或 viewer state key
- 新增元数据提取来源或后台任务
- 将 `view_meta` 中的元数据迁移到专表
- 下线 `view_meta.tagIds` 兼容字段
- 修改 `archive/cards` 返回的元数据字段
