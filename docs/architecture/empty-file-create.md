# 新建空文件与回执核对

桌面端与 CLI 的 `fs create-file`、`fs create-status` 共用[专用接口](../../internal/transport/http/router/routes_upload.go)。创建、预演和查回都要求登录并核对当前资料库读写权限与访问锁。仅创建零字节的 `text/plain; charset=utf-8` 文件。普通[直传](upload-direct-design.md)和[原地保存](conditional-file-write.md)沿用原契约。

## 请求

| 意图 | 方法与路径 | 成功时的 `state` |
| --- | --- | --- |
| 创建或按原请求重试 | `POST /api/v1/nodes/empty-file` | `committed` |
| 预演 | `POST /api/v1/nodes/empty-file?dryRun=true` | `validated` |
| 只查回执 | `POST /api/v1/nodes/empty-file/status` | `committed`、`uncommitted`、`unknown` |

三者发送同一份 UTF-8 JSON 对象，最多 16 KiB。六个字段都必填，名称区分大小写，拒绝重复、额外字段和表外查询参数。预演标记只放在创建路径的查询串，显式 `dryRun=false` 也会被拒绝。

- `clientOperationId` 形如 `ef1-<13 位 Unix 毫秒>-<32 位小写十六进制随机数>`。每次新建意图生成一次。首次执行窗口为签发后 24 小时，允许客户端时钟最多快 5 分钟。
- `libraryId`、`parentId` 均为正整数，使用实际父目录 ID。目录失效时不回退到根目录。
- `name` 和 `ext` 分别传主名和不带点的扩展名。无扩展名时显式传 `ext: ""`。例如 `.env` 保留完整主名，`笔记.草稿.txt` 拆成 `笔记.草稿` 和 `txt`。
- `storageProvider` 指定存储别名。调用方不传正文、对象键、MIME 或重名策略。同名冲突返回 HTTP 409 和 `reason: "NODE_NAME_CONFLICT"`。同一账号下已有回执与本次参数不符也会返回 409，不按重名处理。

## 回执与恢复

成功响应沿用 `code/message/data/request_id`。核对 `data` 回显的六个字段以及 `state`、布尔值 `replayed`。预演响应带 `X-Omniflow-Dry-Run: true`，`data` 形如 `{"dryRun":true,"result":{...}}`，以上字段在 `result` 中。

- `committed` 才会带创建时的 [node 快照](../../internal/domain/node/node.go)。首次提交 `replayed` 为 `false`，查回或重放已提交回执时为 `true`。核对正数 ID、文件类型、库、父目录、名称、扩展名、存储别名、非空桶和对象键、固定 MIME。零值 `fileSize` 及空后缀在快照内可省略。文件可能已改名、改写、移动或删除，使用前按 ID 请求 `GET /api/v1/nodes/:nodeId` 核对现状。
- 其余状态均无 `node`，`replayed` 为 `false`。`validated` 表示预演通过，已有回执也只返回验证结果。预演不上传对象、不提交节点和回执，也不保证实际存储写入成功。
- 响应丢失或超时后，向同一后端以原账号、原操作号和全部原参数查回。`uncommitted` 仅表示本次查询时尚无提交回执，先前请求仍可能到达。只允许用原请求重试。
- 提交后回执保留 7 天。回执过期或超出首次执行窗口且无有效回执时，查回返回 `unknown`，执行返回 HTTP 410。遇到 `unknown`、查回失败、回执残缺或旧服务缺少路由时，保留操作号和原位置供核对。禁止换号自动重发、按同名项认领、回退到建节点再写内容或删除节点。

[用例](../../internal/usecase/empty_file.go)按账号与操作号串行处理创建和查回，复用上传会话表。在独立对象键上写入并核验空内容后，节点和回执同事务提交。明确回滚时仅尝试清理本次对象。提交结果不明时保留对象，异常中断或清理失败可能留下未引用对象。
