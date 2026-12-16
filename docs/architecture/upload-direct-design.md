# 资料库直传 MinIO

更新时间 2026-12-16

## 1. 背景与决策

桌面端和 CLI 通过同一组接口创建上传会话、申请签名、提交结果。文件字节由客户端直接 PUT 到对象存储，Go 服务负责权限、会话和节点事务。客户端按分片汇总传输进度，完整上传后还需取得节点回执。

- PostgreSQL 的 `upload_sessions` 表保存会话和完成回执。客户端要在重启后核对提交，需要保留 `clientOperationId`。复用未完成分片还需保留 `uploadId` 和可重新定位的同一份源文件。
- 会话租约默认 24 小时，可续约。预签名地址默认一小时有效，过期需要重新签发。完成回执保留七天。
- 后端在初始化阶段生成存储键 `libraries/{libraryId}/{uuid}.{ext}`，后续请求按 `uploadId` 查找对应对象。

## 2. API 契约

| Method | Path | 说明 |
|---|---|---|
| POST | `/api/v1/upload/init` | 创建会话，返回 `uploadId / storageKey / mode / partSize / totalParts / expiresAt` |
| POST | `/api/v1/upload/parts/sign` | 颁发分片预签名 URL（默认 1h），隐式续约 lease |
| GET | `/api/v1/upload/parts?uploadId=…` | 透传 MinIO ListParts，断点续传支持 |
| POST | `/api/v1/upload/:uploadId/renew` | 心跳续约，仅刷 lease 不签 URL |
| POST | `/api/v1/upload/complete` | 提交分片清单（multipart）/ 校验对象（single），幂等创建 node |
| GET | `/api/v1/upload/complete/status?clientOperationId=…` | 核对 complete 的权威结果 |
| DELETE | `/api/v1/upload/:uploadId` | MinIO Abort + 删 session 行 |

**分片布局**由[初始化计划](../../internal/usecase/upload_session_parts.go)决定。定长上传需要提供确定的正数 `fileSize`，在上传期间始终使用本次 `init` 返回的 `partSize`、`totalParts` 和 `mode`。

- 不超过 16 MiB 的文件使用 `single`，整个对象用一次 PUT 写入，签名编号为 1。
- 更大的文件使用 `multipart`。片长取 16 MiB、配置的 `upload.chunk_size_bytes` 和满足 10,000 片上限所需的最小整 MiB 片长三者中的最大值，且不超过文件长度与 5 GiB。按默认配置，6 GiB 的文件分成 384 片，单个文件超过 156.25 GiB 才需要调大片长。
- 超过 10,000 个 5 GiB 分片可覆盖范围的文件在创建存储会话前拒绝。各部署仍需遵守具体存储端的限制。参见 [S3 分片限制](https://docs.aws.amazon.com/AmazonS3/latest/userguide/qfacts.html)。
- 签名可请求范围内的任意子集，也可为重试重新签发同一片。合并前要求每片有且仅有一个非空 ETag，按编号归位后提交。签名与完成只依赖会话持久化的片长，热更新配置不会改变既有会话的分片边界。

**未知长度的流式上传**复用同一组端点和权限。先部署服务端，新客户端需核对初始化应答后再传输。

1. `init` 必须显式传 `streaming: true`、`fileSize: 0`、`strictParent: true`、有效的 `parentId` 和非空 `storageProvider`，同时提供 `libraryId` 和 `fileName`。返回 `streaming: true`、`mode: "multipart"`、`totalParts: 0`，片长取配置值并限制在 16 MiB 至 5 GiB。未声明流式上传时继续拒绝零字节文件，定长响应省略 `streaming`。
2. 使用返回的片长依次上传，片号为 1 至 10,000。末片可以不足一片，刚好整片结束时无需额外空片。默认单流最大 156.25 GiB。超过上限需取消。列片、签名、续约、取消与过期回收沿用原端点。
3. 源端正常结束后，`complete` 传实际正数 `fileSize`、连续完整的 `parts` 和稳定的 `clientOperationId`。服务端按实际长度计算片数，核对存储列片的编号、ETag 和每片长度。合并后用 HEAD 复核总长，再按正常流程创建节点。若上次合并已成功而分片会话消失，重试时按本会话唯一对象键和 HEAD 长度恢复。源端出错应取消，提交状态不确定时先核对回执。
4. PostgreSQL 保留现有表结构。流式待完成会话以 `multipart` 和 `file_size = 0` 表示，真实长度在节点和回执提交的同一事务中写回。字节数始终按验证通过的最终长度登记。显式选择存储沿用定长上传语义，路由条件 `maxFileSizeBytes` 仅用于自动选路。服务端当前未另设账号或资料库字节配额，部署端的对象容量限制仍然适用。

**conflictPolicy** 在 `complete` 阶段透传给 `NodeUseCase.Create`，支持 `error / auto_rename / replace`。Session 表不存策略，避免 schema 漂移。

`init` 可选接收 `strictParent=true`。该标志只保存目标目录语义，不改变普通上传默认值；启用时 init 先要求 `parentId` 是当前资料库目录，complete 再次要求同一目录存在且属于该资料库。父目录删除或跨库后返回 404/参数错误，不回退资料库根目录。Agent file-output 和流式上传使用此标志。普通文件上传继续允许省略。

**complete / reconciliation 契约**：

- 新客户端在 complete body 中传稳定、最长 128 字符的 `clientOperationId`；旧客户端未传时，后端使用 `upload:<uploadId>` 保持兼容。
- `upload_sessions.status` 从 `pending` 转为 `committed`，并保存 `completed_node_id / completion_result / completed_at`；node 创建与回执写入同一个 PostgreSQL 事务。
- 重复 complete 使用同一 operation 时直接重放已保存的 node；multipart complete 响应丢失时，后端可用对象 `HEAD + size` 确认 MinIO 是否已完成。
- 单次 PUT 的对象明确缺失或存储长度与申报值不符时返回参数错误。遇到 HEAD 网络故障或合并成功后无法确认对象时保留完成操作，客户端按结果不明处理。
- status 查询当前只返回 `unknown / committed`；`committed` 同时返回提交时的 node 快照。未命中、其他 actor、过期回执及 pending 均返回 `unknown`。pending 包含 complete 已认领、对象正在完成或节点事务尚未提交的状态，不能证明最终未提交。协议类型中的 `uncommitted` 仅为旧客户端兼容保留，当前后端没有可证明终局未提交的持久状态，不再由 pending 推导该值。
- 网络错误、`408 / 429 / 5xx` 属于提交结果不确定，客户端先查询 status；仍不明确时保留 session，禁止自动 abort、重传或创建第二份结果。
- `404 / 410` 和其他明确 `4xx` 属于确定失败，可按普通失败路径收尾。

**鉴权语义**：
- 所有端点校验 actor 与 `upload_sessions.actor_id` 一致；
- 不一致 / session 不存在统一返回 `404`（防 uploadId 枚举）；
- lease 过期返回 `410 Gone`（客户端需要重新 init）。
- status 是查询例外：未命中或跨 actor 返回 unknown；命中当前 actor 的 session 后必须重新通过该库 read 权限，权限已撤销返回 403，不泄露已存 node 回执。此次加固不改变 Complete 的既有重放分支。

## 3. 双层 TTL 模型

```
init     ──→ pending lease 24h, no URL
sign     ──→ URL 1h, lease 顺手刷新到 now+24h
PUT      ──→ MinIO 直接验签
renew    ──→ pending 且未认领时刷新 lease
complete ──→ committed receipt 7d
abort    ──→ 原子认领 cleanup，回收对象后删行
```

- **lease（DB 字段）**：粗粒度的“会话还活着”信号。前端心跳每 8h 一次（TTL/3）显式 renew；任何 sign / list-parts 请求都会顺手刷。
- **URL 签名**：细粒度的“这个 URL 还能用”信号。无状态，不可改。过期或 5xx 时客户端重新 sign，不需重新 init。
- **operation 认领**：complete、abort 和 janitor 通过数据库条件更新互斥。complete 在临界过期时至少续出 15 分钟操作租约，janitor 不会根据过期快照误删正在提交的对象。
- **完成回执**：committed 行仅用于短期结果重放；7 天后 janitor 只删回执，不删除 node 或对象。

客户端可在 init 前自行生成并保存稳定 `clientOperationId`，但后端只在 complete 认领时将它绑定到 session；init/PUT 期间按该 ID 查询仍可能 unknown。失败后清除认领或 abort 删除 session 也会变为 unknown，不能据此推断“肯定没提交”并新建上传。跨重启查询只需相同 actor 的有效登录与原 operation ID，不需要原沙箱存活；7 天回执过期以后仍须保持未知，不自动重放。

后端不需要持久化签名状态，所有 URL 校验由 MinIO 自己完成。

## 4. 客户端覆盖

- 桌面端本地文件与浏览器入库共用直传会话。客户端决定数据来源、传输并发和缓冲预算，服务端接收相同的分片清单。详见[前端直传](../../../omniflow-app/docs/upload-direct-architecture.md)。
- CLI 命令为 `of upload file --library-id N --file PATH [--parent-id N] [--storage-provider X] [--conflict-policy P]`。[分片执行器](../../internal/transport/cli/command_upload_parts.go)复用同一文件句柄，按片读取，每批最多四路并发。整批签名核对通过后才发起 PUT。预签名地址仅允许 HTTP(S)，拒绝带用户信息或片段的地址，不跟随重定向。错误输出不回显地址与存储响应体。
- CLI [标准输入](../../internal/transport/cli/command_upload_stream.go) 使用 `of upload file --library-id N --parent-id D --storage-provider X --stdin --name NAME`。串行上传，每次只缓存一个分片，客户端接受的片长上限为 256 MiB。标准输入只提供字节和 EOF，外部管道生产者的退出码无法从 EOF 得知。
- CLI [单片 PUT](../../internal/transport/cli/client_presigned_put.go) 从建立连接开始计时，每次读取到新请求数据后重置 60 秒空闲时限，最后一次读取后等待存储确认也适用此时限。持续上传不限总耗时。成功响应需读完整片，确认响应体完整且不超过 8 KiB，并取得 ETag。空闲超时、提前应答或回执截断等传输失败，以及 408、429 和 5xx，仅重签并重传失败的片，最多重试两次。主动取消不重试。
- 提交前发现文件大小或修改时间变化时取消。SIGINT 和 SIGTERM 在上传阶段先停止并等待在途 PUT 退出，再尝试 abort。提交请求已经发出时，取消或成功响应缺失节点 ID 都走状态核对，结果不明确时保留会话。

## 5. Janitor

`NewUploadSessionUseCaseWithJanitor` 每五分钟检查一次到期会话，服务退出时由 bootstrap 停止。
- 扫 `repo.ListExpiredBefore(now)`；
- 对 pending 行先用 `expires_at` 条件原子认领；认领成功后回收 multipart 分片及可能已经合并的对象，single 同样删除已 PUT 对象；
- 对 committed 行只删除过期回执；
- 显式取消与过期回收使用同一清理逻辑。对象存储确认分片会话已不存在时继续清理最终对象。取消分片、访问存储或删除对象失败时保留已认领行，短租约过期后重试。

如果对象存储已接受新会话而数据库建单失败，服务会尝试立即取消分片。此时若对象存储同时不可达，数据库中可能没有可供后台扫描的记录。建议在存储端配置未完成分片的生命周期清理，并为长任务留足时间。

## 6. 数据访问

- `upload_sessions` 表的所有 CRUD 走 gorm/gen 生成的 query 方法（`q.UploadSession.WithContext(ctx)…`）；
- 唯一例外是迁移文件 `docs/schema/2026-05-07-upload-sessions.sql`；
- 事务边界放在 usecase 层：MinIO complete 是事务外副作用；node 创建与 `committed` 回执写入同一个 PostgreSQL 事务，成功审计只在事务提交后记录。
- `upload_session_completion.go` 负责提交、认领、回执解码与核对。`upload_session_parts.go` 计算分片布局并核验清单。`upload_session.go` 保留初始化、签名、列片、续约、取消及过期回收。

## 7. 不变约束

1. 后端只接收上传元数据和提交清单，客户端直接向预签名地址写入对象内容。
2. 每次签名和提交都需要校验当前账号和资料库权限，`clientOperationId` 仅用于幂等和状态核对。
3. 更换对象存储实现时，需验证预签名、ETag、列片分页、取消、缺失对象的错误映射和服务端容量限制。

## 8. 旧调用迁移

原进度仓储和分片代理已移除。上传走[会话路由](../../internal/transport/http/router/routes_upload.go)与[用例](../../internal/usecase/upload_session.go)。租约落库，客户端汇总字节进度。桌面端接入方式见[前端直传](../../../omniflow-app/docs/upload-direct-architecture.md)。

`http:upload:formdata` 保留：仅服务于头像这类小文件、走后端 `POST /api/v1/files/upload` 代理保存的旧链路。

## 9. 状态核对回归

[流式会话测试](../../internal/usecase/upload_session_stream_test.go)覆盖签名边界、权限撤回、列片校验、最终尺寸、事务和幂等重放。[标准输入测试](../../internal/transport/cli/command_upload_stream_test.go)验证整片、末片、空输入、错误中止和返回值。

[分片与清理测试](../../internal/usecase/upload_session_parts_test.go)使用尺寸计算、假存储及 SQL mock 验证分片边界、签名范围、提交清单和失败后清理。[CLI 传输测试](../../internal/transport/cli/command_upload_parts_test.go)用本地 HTTP 样例验证末片长度、单片重签、缺失签名、预签名脱敏和提交核对。[单片 PUT 测试](../../internal/transport/cli/client_presigned_put_test.go)使用隔离时钟和本地 HTTP 样例验证慢速上传、空闲超时、主动取消、提前应答、异常回执和签名地址校验。大文件样例只校验布局，未进行同等体积的真实传输。

`upload_session_status_test.go` 使用 sqlmock 验证同一 operation 先 pending/unknown 后 committed、未命中/过期/非完成状态保持 unknown、查询限定 actor，以及命中回执后的当前资料库 read 权限。权限撤销返回现有 403 语义，未命中不查询或披露其他 operation 的库归属。测试不读写真实资料库，不新增 schema 或 endpoint。
