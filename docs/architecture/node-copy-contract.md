# 内部节点复制契约

更新时间 2026-12-01

## 概述

桌面端的「复制到…」、HTTP 和 CLI 支持在同一资料库内或两个资料库之间复制文件和目录。桌面 Agent 的 `file.copy` 工具目前在当前资料库内操作。每个副本有独立节点与对象 key，源文件和副本可以分别编辑、删除。

## HTTP

`POST /api/v1/nodes/:nodeId/copy`，挂载组内为 `/nodes/:nodeId/copy`。

请求体：

```json
{"libraryId":3,"targetLibraryId":7,"parentId":10,"name":"report-copy.xlsx","recursive":false,"conflictPolicy":"error"}
```

- `libraryId` 为源库 ID。`targetLibraryId` 为目标库 ID，省略时使用源库。`parentId` 为目标库中现存目录的 ID，选择根目录时传入其节点 ID。各 ID 均为正整数。
- `name` 可省略，保留源名称；提供时是完整文件名，后缀从最后一个点拆分。目录名不拆后缀，隐藏文件 `.env` 保持完整主体。
- `recursive` 默认 `false`，复制任何目录（包括空目录）均须显式 `true`。
- `conflictPolicy` 默认 `error`，只支持 `error`、`auto_rename`，不覆盖已有节点。
- `?dryRun=true` 或 `?dry_run=true` 使用同一校验和数据库创建链路，最终回滚；不上传、删除对象，不创建异步任务。只读 `StatObject` 检查全部源文件可达性、大小和配置 bucket。

沿用 `code/message/data/request_id` 外壳，成功 `data`：

```json
{"node":{"id":20,"name":"report-copy","ext":"xlsx","type":"file","parentId":10,"libraryId":7},"copiedCount":1,"affectedParentIds":[10],"dryRun":false}
```

`node` 为常规节点对象；`copiedCount` 包括根副本和全部后代；`affectedParentIds` 为现存目标父目录，不包含未变化的源父目录。预演返回计划数量、解析后的名称，根副本 `id=0` 且无 `storageKey`，不得拿预演结果继续操作。数据库序列可能因预演产生间隙。

## 约束与失败语义

- 同库复制要求库写权限。跨库复制要求源库读权限和目标库写权限，拒绝时返回 `403`。任一受保护库缺少有效授权均返回 `423 LIBRARY_LOCKED`。两库均受保护时，请求头可携带两个以逗号分隔的授权。预演和正式执行均验证双方权限。详见[资料库访问锁](library-access-lock.md)。
- 源节点与目标父目录分别按指定资料库查询。节点缺失、已删除或不属于对应资料库时返回 `404`。
- 禁止复制资料库根、复制到自身或自身后代；参数和资源超限返回 `400`。
- 同名默认 `409`，`auto_rename` 沿用同级锁和编号规则。
- 每次最多 1000 个节点（含目录）、总文件内容最多 1 GiB、服务端最多 120 秒。目录按层限量枚举，不先无限加载整棵树。
- 同步复制的 HTTP 响应写入时限为 125 秒，为 120 秒的业务时限预留回执时间。CLI 请求时限为 130 秒。失败回滚后的对象清理使用独立时限；接近业务超时且清理缓慢时，调用者仍可能先断开，应先核对目标目录。
- 无对象绑定的元数据文件、失配 bucket、不可达 provider、缺失对象明确失败，不伪造空文件成功。源对象大小变化返回 `409`。
- 复制保留名称、类型、文件字节、MIME 和存储位置；本轮不复制标签、内置浏览类型、归档模式、视图配置、历史、回收站内容。新节点使用普通创建的默认展示配置。
- 每个源文件沿用原 provider 和 bucket，在该存储中上传 `libraries/<目标库 ID>/<UUID>`。副本的节点、文件元数据及存储对象记录均归目标库。

## 事务和对象生命周期

跨库时按 ID 顺序共享锁定两个活跃库，并复核访问授权。资料库删除和锁策略更新会与复制事务串行执行。再锁定源节点和目标目录，枚举并校验全部对象，通过现有创建链路在单事务内创建副本树。只有全部数据库创建校验成功后才开始流式复制。源节点共享锁与已有内容替换的更新锁互斥。目标库的目录树版本与副本一起提交，预演或失败时一并回滚。源库的目录树版本保持原值。

对象写入失败时事务回滚，清理本次随机 key，使用独立且有限的清理超时。提交返回错误且事务回调已完成时，提交结果不明：保留全部新对象，错误含候选根 `nodeId`，禁止自动重试或误删可能已经引用的对象。网络响应丢失也应先检查目标目录。未提供操作 ID 的同步调用需人工核对目标目录。后台复制可用同事务回执确定原事务是否提交。只有成功封存为失败时才清理本次已登记的对象；进程在对象上传后崩溃可能留下孤立对象。

成功及预演写 `node.copy` 审计，日志区分 `dry_run`；提交不明和清理失败分别记录事件。该同步复制适合有界基础整理，不提供全资料库的一致性快照或超大复制后台任务。

## 后台复制与进度

在同一复制请求体中提供规范非零 UUID 字段 `operationId`，服务端登记后即返回任务。HTTP 客户端断开或工作区关闭后继续执行。部署前执行增量迁移 [node-copy-tasks](../schema/2026-12-01-node-copy-tasks.sql)。

- `GET /api/v1/copy-tasks/:operationId` 查询状态及最终回执。`GET /api/v1/copy-tasks` 返回本人最近 100 项内有权读取的任务列表。列表加 `?visibleOnly=true` 只显示已满一秒的任务和失败任务。查询重新验证源库与目标库的权限和临时解锁授权，列表略过当前不可访问的资料库。
- `running` 可包含准备目录和检查对象阶段。扫描完后发布 `totalFiles` 和 `totalBytes`；`transferredBytes` 累计目标上传器从源流实际读取的字节，`completedFiles` 只计算目标上传已成功返回的文件。进度约每 300 毫秒更新一次。零字节文件计入文件数。最后提交之前仍属于执行中。
- `completed.result` 与同步复制回执相同，在节点与元数据所在事务中保存。`failed` 有错误说明，已读字节可能大于零，失败时仍回滚节点并按对象生命周期清理。后端异常退出且超过 120 秒时限和 30 秒收尾期后，未登记终态的操作显示 `interrupted`。此时保留操作 ID。再次显式提交原操作时，用条件更新与最终提交竞争同一任务行。若原事务未提交，则将旧任务封存为失败，之后可以显式发起新操作；若原事务已提交，则返回原回执。
- 同一身份与操作 ID 再次提交完全相同的参数，复用同一任务，包含失败和中断结果。改参数沿用原 ID 返回 409。访问权限和两端的库锁每次重新校验。每个服务进程同时最多执行 4 个后台复制；容量已满时未登记的新请求返回 409。
- 每项任务适用原有的节点、字节、执行时限与事务规则；预演即使提供 `operationId` 也只返回同步预演结果，不创建任务。

## CLI 与验证

```bash
of fs cp --library-id 3 --node-id 9 --parent-id 10 --name copy.txt --dry-run --json
of fs cp --library-id 3 --node-id 9 --parent-id 10 --async --json
of fs copy-tasks --visible-only --json
of fs copy-tasks --operation-id 355fa46a-077e-41f7-a328-dd382e6e84c0 --json
of fs cp --library-id 3 --node-id 12 --parent-id 10 --recursive --conflict-policy auto_rename --json
of fs cp --library-id 3 --node-path '/文档/说明.md' --target-library-id 4 --parent-path '/收件箱' --dry-run --json
```

源节点用 `--node-id` 或 `--node-path`，目标目录用 `--parent-id` 或 `--parent-path`，两端可混用 ID 与路径。源路径在 `--library-id` 中解析，目标路径在 `--target-library-id` 中解析，省略目标库时沿用源库。文件路径包含后缀，目标路径 `/` 指向目标资料库的根目录。复制请求超时 130 秒，遇到错误后由调用方核对目标目录。CLI 普通会话访问受保护库会收到 HTTP 423。授权流程见[资料库访问锁](library-access-lock.md)。

自动化测试使用 SQL mock、fake storage 和 HTTP mock。覆盖独立对象字节、事务成功/回滚/提交不明、完整预演、冲突、递归、根保护、子树保护、资源枚举上限、存储错误、权限及 HTTP/CLI 契约。

测试资料库的端到端验收覆盖同一操作重放、源与副本字节比对、160 个文件共 20 MiB 的中间进度、快速结果过滤以及失败后的结果核对。

维护时必须同步路由、CLI 参数、资源限制、失败语义和本文档。
