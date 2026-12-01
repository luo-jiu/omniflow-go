# 节点标签增量契约

更新时间：2026-11-29

## 权威与边界

`node_tag_rel` 是正式直接关系，节点搜索与标签读取以此为准。`nodes.view_meta.tagIds` 仅投影内容标签，供旧查看器读取。库标签定义与分页检索见 [资料库标签与分页检索](library-tags.md)。

## HTTP

- `GET /api/v1/nodes/:nodeId/tags?libraryId=3`：资料库读授权后，在节点共享锁事务内读取正式关系，返回直接标签 ID。可以传 `usage=content` 或 `usage=file_label` 筛选范围。停用、删除的已绑定定义依然计入，便于显式移除。
- `PATCH /api/v1/nodes/:nodeId/tags`：资料库写授权；body 为 `{libraryId,addTagIds?,removeTagIds?}`。
- 每组最多 100 个正整数 ID，两组至少一个 ID，不接受重复或交集。跨库或已删除节点返回 404。
- 新增定义必须属于当前库、已启用且未删除，不再校验定义创建者和旧 target policy。未迁移的 `legacy` 定义不允许新增绑定。
- 移除允许清理本库停用或软删除定义，也允许清理本库实际绑定的历史定义。不全量替换未指定关系。
- 结果为 `{nodeId,libraryId,parentId,tagIds,affectedParentIds,dryRun}`；`tagIds` 是完整直接关系 ID 快照。取得显示名称可用 `GET /tags?libraryId=3&ids=...` 或 `nodeId`。
- `dryRun=true` 执行同一校验和 SQL 后回滚，沿用 `data:{dryRun:true,result:...}` 与 dry-run header。

## 事务与旧 viewer

usecase 开启事务并要求事务管理器。repository 锁节点 `FOR UPDATE`，按 ID 顺序共享锁指定定义。新增使用 `ON CONFLICT DO NOTHING`，删除限定 library/node/明确 tag ID。随后读取完整关系返回写入回执。涉及内容标签时，以相同事务同步 `tagIds` 的内容投影，用 RawMessage 保留其他 metadata 和大整数精度。只改文件标签时只写关系表。

内容标签增删成功时删除旧 `viewMeta.tag` 自由文本，避免清空正式标签后旧文本再次出现。只改文件标签时保留历史内容文本。尚无正式内容关系的旧文本用作兼容展示。

普通 `PUT /nodes/:id` 不再把 `viewMeta.tagIds` 写回关系：传入的 tagIds 被忽略，保留行锁内的当前投影。旧 `tag` 文本同样只保留当前值，增量清除后不会被陈旧快照复活。即使旧编辑窗口晚于 Agent 增量操作保存，也不会覆盖正式关系。旧 viewer 主动改标签必须使用 PATCH。

并发 delta 由节点锁串行化。网络或 commit 异常不表示已回滚；客户端重新读取核对，不自动重复写。dry-run 不触碰 MinIO、Redis 或文件。

## CLI 与验证

```bash
of fs tags --library-id 3 --node-id 9 --json
of tag ls --library-id 3 --path '/测试/测试说明.md' --usage file_label --json
of fs tags-update --library-id 3 --node-id 9 --add-tag-ids 2,3 --remove-tag-ids 4 --dry-run --json
```

`fs tags`、`fs tags-update` 接受节点 ID 或库内文件、目录的完整显示路径，两者互斥。查询名称和属性可用 `tag ls --path` 或 `tag ls --node-id`，按 `hasMore` 续页。路径不存在或有歧义时命令会报错。批量色点查询只返回有可显示文件标签的节点。空数组和不存在的节点可用 `fs tags` 分辨。

专项覆盖库边界、读写权限、启停/删除状态、事务提交与 dry-run 回滚、未知关系保留、metadata 大整数与旧文本清理、旧全量快照不覆盖标签。sqlmock 不等于真实数据库并发或规模验收；后者必须使用非第一个资料库。
