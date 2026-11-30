# 节点元数据查询契约

更新时间：2026-11-30

## 概述

为 Agent 和 CLI 提供不依赖 UI 展开状态的资料库浏览与搜索。查询只访问数据库，不访问 MinIO，不创建或修复资料库根节点，也不写入节点或对象内容。

## HTTP

`POST /api/v1/nodes/metadata/query` 沿用认证、资料库读权限与 `code/message/data/request_id` 外壳。

请求字段：

| 字段 | 规则 |
|---|---|
| `libraryId` | 必填，授权后才能读取 |
| `mode` | `root` / `children`（默认）/ `search` / `node` |
| `parentId` | 仅 children，省略或 0 表示根目录 |
| `ancestorId` | 仅 search，限定目录子树 |
| `nodeId` | 仅 node，必填 |
| `keyword` | 字面量名称子串，不区分大小写，最多 512 字节 |
| `names` | 最多两个精确存储名称，用于路径解析的完整文件名与去扩展名候选 |
| `nodeType` | `dir` / `file` |
| `tagIds` / `tagMatchMode` | 最多 50 个标签，ANY（默认）/ ALL |
| `includeCovers` | 可选布尔值，默认关闭。开启后，为本页内置媒体目录返回有序的封面图片节点 ID |
| `limit` / `cursor` | 默认 50，最大 100；续页使用上次 nextCursor |

root / node 不接受筛选或游标，目录与子树范围必须属于当前资料库。非法参数映射现有参数错误，缺失节点映射 404，权限错误沿用原有读权限语义。

`data` 包含 `root`、`entries`、`hasMore`、可选 `nextCursor`。节点字段为 `id/libraryId/parentId/name/type/path/ext/mimeType/fileSize/storageProvider/storageProviderLabel/builtInType/archiveMode/updatedAt`，`builtInType` 与 `archiveMode` 始终返回，后者为 `0/1`；`updatedAt` 保留 RFC3339Nano 精度，可作为节点配置的版本条件。其他可选字段省略；不返回对象键、endpoint、bucket、viewMeta 或凭据。根路径为 `/`，不包含资料库显示名；文件路径补足扩展名。损坏或缺失祖先链时不提供 path，不虚构位置。

`entries[].coverNodeIds` 只包含同一资料库内可生成缩略图的候选图片。普通漫画、视频、音频、ASMR 目录最多一张，图集及归档最多三张。顺序为指定封面、直属归档单元代表图、直属图片，重复 ID 只出现一次。每个归档最多取排序最前的 12 个直属单元，查询不递归展开下级归档。文件、普通目录和缺图项省略该字段。客户端进入视口后再按这些 ID 请求 `cover` 缩略图，存储离线时保留类型图形。

## 分页与实现边界

按节点 ID 升序 keyset 分页，读取 limit+1 判断续页。游标绑定规范化查询的 SHA256，不是授权凭证；每次请求独立验证身份和资料库权限。续页可以调整 limit，不能更改筛选条件。

查询有 10 秒上下文期限。分页不是事务快照，并发新增、移动、删除可能影响结果。常规查询使用生成 model 的 GORM 链式条件，递归 SQL 仅用于子树范围和规范祖先路径，包含资料库、软删除和环路约束。

标签过滤以 `node_tag_rel` 的直接关系为准，不继承目录标签。ANY 使用无分组的关系半连接；ALL 对每个请求标签分别求交集，允许优化器先使用稀有标签缩小候选。关系查询同时带 `node_id > cursor`，不只在外层节点表限制游标。节点结果分页后，才为当页补齐文件元数据和祖先路径。

标签定义归属、停用/删除回显和查询索引见 [资料库标签与分页检索](library-tags.md)。节点 metadata 查询不返回完整标签定义或 tagIds；需要展示时可通过标签接口的 `nodeId` 查询当前节点，已持有标签 ID 时可使用 `ids` 回显。

## CLI

`of fs browse --library-id <id> --mode root|children|search|node --json`。筛选字段使用 kebab-case flags；内置目录封面使用 `--include-covers`，node 模式使用 `--node-id`。CLI 不解析物理存储、不绕过 HTTP，读取无持久化副作用，不需要 dry-run。

## 验证

单测覆盖权限优先、跨库拒绝、纯根读取、游标范围、分页限额、GORM SQL 范围与转义、元数据安全投影、HTTP 参数及 CLI 请求契约。集成测试不得使用第一个资料库。

2026-10-02 已用 100 万节点、1 万标签、440 万关系的临时合成数据核对查询改写。热门＋稀有 ALL 与深翻页 ANY 的核心 SQL 执行时间明显下降，脚本也校验了 ALL 完整交集一致。具体数据、可重复命令与限制见 [标签规模基线](library-tags.md#可重复的规模基线)。该结果不包含鉴权、路径投影、网络与界面，不作为端到端延迟承诺。

历史真实验收（2026-09-08）：本机 API 与 Electron 在非第一个 win 资料库完成根目录两页 keyset、目录子树搜索、逐段精确解析、缺失路径失败和单节点查询；内部音频保存后读取实际输出节点通过。当时 Go 全量测试通过，未替换云端 API 镜像。离线 Windows MinIO 不阻断数据库元数据查询，但搜到元数据不表示对象内容可读。
