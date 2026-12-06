# 存储迁移设计

## 目的与边界

存储迁移把节点子树（文件夹或单个文件）下的所有 `storage_objects` 物理对象从一个 provider 搬到另一个 provider，
节点元数据保持不变，仅 `node_files.storage_object_id` 引用切换到新对象。

入队侧：HTTP / CLI 两种入口；执行侧：bootstrap 启动的 worker pool；进度反馈：HTTP 轮询（5 s）。

不在 v1 范围内：
- 检疫期（`keep_source_days`）
- WebSocket / SSE 实时推送
- 跨 provider SHA256 校验（v1 仅校验 size）
- 处理任务（转码 / 归档）的真实 executor
- 暂停 / 续作（取消时保留已完成项）

## 表结构

详见 `omniflow-go/docs/schema/2026-05-09-migration-tasks.sql`，要点：

- `migration_tasks(id text PK, actor_id, library_id, root_node_id, target_provider, status, total/completed/failed/skipped objects, total/transferred bytes, current_object_key, error_message, timestamps)`
- `migration_task_items(id bigserial, task_id, storage_object_id, source_provider/bucket/key, target_storage_object_id, target_key, file_size, status, error_message, timestamps)`
- worker 抢任务索引：`(status, id) WHERE status='pending'`
- ID 类型：`migration_tasks.id` 是 text（UUID 或 `mtk_xxx` 等业务 ID），子项是 bigserial

## 状态机

任务级：`pending → running → (completed | failed | canceled)`
子项级：`pending → running → (done | failed | skipped)`

转换规则：
- 任务创建时为 `pending`。worker 首次领取子项时，在同一条 SQL 中将子项和任务置为 `running` 并写入开始时间。
- 所有子项进入终态后聚合到任务终态：全部 done → completed；任意 failed → failed；混合 skipped 不计为失败
- 取消与切换文件引用通过任务行锁互斥。取消先提交时，任务进入 `canceled`，处于 `pending` 或 `running` 的子项记为 `skipped`，文件继续使用源存储。此前 `done` 的文件继续使用目标存储，此前 `failed` 的子项保留失败记录。最后一项先提交时，任务已经结束，取消返回 409。
- 执行取消的服务在事务提交后中断本进程中该任务的网络请求。其他服务实例在报告进度或切换引用时核对数据库状态，并清理已上传但未采用的目标对象。
- v1 不支持暂停 / 续作

## 安全切换流程

每个子项的处理是事务原子的，避免节点指向不存在的对象：

1. 核对源存储当前 bucket 与子项记录相同，再通过 `source.GetObject(key)` 读取对象。
2. `target.Upload(target_key, reader, size, contentType)` → 流式直传。每个正在传输的对象最多每 2 秒将交给上传器的新增字节累加到任务的 `transferredBytes`，并行子项分别计量。传输失败或取消时保留已报告的字节。
3. `target.StatObject(target_key)` → 校验 size 一致；不一致则 `target.Delete(target_key)` + 子项 failed
4. **事务内**：
   - 锁住仍在执行的任务。已取消时回收目标对象，保留源对象和现有引用。
   - INSERT 新 `storage_objects` 行（target provider/bucket/object_key）
   - UPDATE `node_files SET storage_object_id = new_id WHERE storage_object_id = old_id`（同一 storage_object 的所有引用一起切，绝不创建副本）
   - 软删（GORM Delete）旧 `storage_objects` 行
   - UPDATE `migration_task_items SET status='done', target_storage_object_id=new_id, finished_at=now()`
   - 累加 `completed_objects`，将 `transferred_bytes` 补足该对象尚未报告的差值并更新 `current_object_key`。每个非空对象至少保留最后 1 字节到此时提交，只有校验成功且引用切换后对象才计为完成。
   - 若所有子项已结束，在当前事务内聚合任务终态。
5. 事务提交后清理源对象，限时 30 秒。若事务体成功而提交回执丢失，重新加锁读取子项，核对其状态与目标对象 ID。确认提交后才清理源对象，确认回滚后才清理目标对象。如果数据库暂时无法确认，保留两份对象并记录待核对的任务和子项 ID。清理源对象失败会记录告警。

## Worker pool

- bootstrap 启动 N 个 worker（默认 2，可配置），共享一个 `MigrationUseCase`
- 每个 worker 主循环：`ClaimNextItem`（`UPDATE ... FOR UPDATE SKIP LOCKED LIMIT 1`） → `processItem` → 立即继续
- 抢不到子项时 sleep 5 s 再 poll
- bootstrap cleanup 关闭 stopCh，等待 wg.Wait()

`ClaimNextItem` 是仓储层中**唯一**的 raw SQL 例外（gorm/gen 不直接支持 SKIP LOCKED 并发控制），符合 AGENTS.md 豁免条款。

## HTTP 端点

```
POST   /api/v1/migration/tasks                       入队（支持 ?dryRun=true）
POST   /api/v1/migration/tasks/batch                 多起点一次入队（支持 ?dryRun=true）
GET    /api/v1/migration/tasks?libraryId=N           列举任务
GET    /api/v1/migration/tasks/:id                   单任务详情
POST   /api/v1/migration/tasks/:id/cancel            取消任务（支持 ?dryRun=true）
GET    /api/v1/migration/tasks/:id/items             子项列表（调试用）
GET    /api/v1/libraries/:libraryId/storage-distribution?nodeId=N[&groupBy=provider|bucket]
```

错误语义：404 actor 不一致 / 任务不存在（统一防 task_id 枚举）；409 已终态不能取消；400 参数错误。

`?dryRun=true` 行为：
- 入队 dry-run：跑完所有校验和枚举，返回 `{plannedObjects, plannedBytes, targetProvider, targetBucket, storageObjectIds}`，不落库
- 取消 dry-run：仅校验任务可取消（actor + 非终态），不真正落库

批量入队接受 `{libraryId, rootNodeIds, targetProvider}`，复用单节点迁移的资料库写入、解锁和 provider 校验。起点按传入顺序去重，必须全部属于当前库且有效。有效空目录和已经位于目标 provider 的对象可以跳过。递归枚举只取一个数据库查询快照。父子目录重叠或多个文件共享对象时，每个物理对象只计一次，归到最先覆盖它的起点。

响应为 `{tasks, plannedObjects, plannedBytes}`。预演按已有 `dryRun/result` 包装返回，任务数组为空。执行时只给有待迁移对象的起点创建普通迁移任务，整批在同一事务中提交。用户可逐个查看进度和取消。没有待迁移对象时成功返回空数组和零计数。去重范围是本次入队请求。

## 节点的存储分布

两个分组都校验资料库读取及解锁权限，只查询有效节点和数据库记录。起点可以是文件或目录，已回收的子树不参与统计。存储暂时断连时仍可查询记录。

- 默认 `groupBy=provider` 用于迁移。响应为 `byProvider: [{provider, file_count, total_bytes}]`。这里的数量和大小都按独立存储对象去重。两个文件共用一个对象时只计一次。
- `groupBy=bucket` 用于属性。响应的 `subfolderCount` 统计起点以下所有层级的有效文件夹，排除起点本身。与它同级的 `byBucket: [{provider, bucket, fileCount, totalBytes, unknownSizeFileCount}]` 汇总同一子树中的文件。同一对象的多个文件引用分别计数，大小使用文件记录。每组的 `totalBytes` 仅累加已知大小，`unknownSizeFileCount` 给出缺失大小的文件数。零字节文件的大小已知。
- 缺失的 provider 或 bucket 返回空字符串。文件缺少绑定时仍计入统计。空目录返回 `byBucket: []`，不存在、已回收或属于其他库的起点在此分组下返回 404。该接口不探测文件是否在线。
- 单个文件的节点详情中，已知大小返回数值（含 `fileSize: 0`），缺少有效大小记录则省略该字段。详情保留旧版的桶名回填行为。若桶名来自当前 provider 配置，详情会标记 `storageBucketInferred: true`，属性界面据此区分历史记录与当前配置。

## 共享对象处理

同一 `storage_object_id` 被多 node_files 引用时，迁移其中一个文件夹会自动把所有引用一起切：
- `EnumerateMigrationRoots` 按所有选中起点归集唯一的 `storage_object_id`
- `SwapStorageObject` 的 UPDATE node_files 不限定 node_file_id，按 `(library_id, storage_object_id=old)` 全量切换
- 这种语义保证不重复迁移，也不创建副本
- 切换前锁住源对象，核对入队时的 provider、桶、对象键与大小。若同一行已指向编辑后的内容，或另一个库仍引用该行，本项失败并保留源文件。
- 编辑保存也在提交时核对开始上传时的对象键。迁移已切换引用时，过期的保存返回冲突，临时上传物由编辑链路回收。
- 逻辑文件的大小和 MIME 保留在 `node_files` 上。物理位置通过 `storage_object_id` 读取，新对象沿用已有的内容 SHA-256，ETag 取目标存储的校验结果。

## 客户端覆盖

CLI（`internal/transport/cli/command_migration.go`）：

```
of storage migrate --library-id N --node-id N --target-provider X [--dry-run] [--json]
of storage migration ls [--library-id N] [--status running,pending] [--limit N] [--json]
of storage migration status --task-id T [--items] [--json]
of storage migration cancel --task-id T [--dry-run] [--json]
of storage distribution --library-id N --node-id N [--group-by provider|bucket] [--json]
```

Web UI：
- 文件树右键菜单 → "迁移到其他存储..." → MigrationDialog（拉 storage-distribution + provider 列表 → 选目标 → 入队）
- 入队成功后关闭弹框，保留当前目录。从资料库左下角「上传 → 存储迁移」查看任务，工作区按当前 `libraryId` 读取列表。
- 任务行显示进度条 / 计数 / 字节 / 当前 key / 状态 tag / 取消按钮

CLI 与 Web 共用这些 HTTP 端点。

## 不变约束

1. `UploadTaskInput` / `UploadManagerEvent` 形状不变 —— 嗅探 / 下载 / 上传链路 0 改动
2. `storage_objects` 唯一索引 `(bucket, object_key, provider)` 在迁移后仍成立（new_id 用新 key + 新 provider）
3. 单文件迁移失败不能损坏 node：事务保证 storage_object 切换原子化
4. 同一 storage_object 被多 node 引用时，所有引用一起切，绝不创建副本
5. `migration_task_items.status='done'` 一旦持久化，回滚仅由 v1.1 sweeper 处理（v1 不支持）

## v1.1 / v2 候补

- `keep_source_days` 检疫期（延迟删源）
- WebSocket / SSE 实时进度（替换 5 s 轮询）
- 跨 provider 校验：流式 SHA256
- 暂停 / 续作
- 库级"存储分布仪表盘"`/library/:id/storage`
- 处理任务真实 executor
