# Go API 契约状态摘要

## 1. 当前结论

在 Go 项目根目录运行以下离线测试，查看当前版本实际注册的 HTTP 方法、路径和总数。

```bash
GOCACHE=/tmp/go-build go test -count=1 -v -run '^TestAPI(RouteInventory|AnonymousRequests|ContentCredential)$' ./internal/transport/http/router
```

[路由契约测试](../../internal/transport/http/router/api_contract_test.go)通过 [Gin 装配入口](../../internal/transport/http/router/router.go)读取 `/api/v1`，按方法和路径分别计数，含 HEAD 和 OPTIONS，排除独立的 `/healthz`。测试核对直传和新建空文件协议、已移除入口、未登录响应和正文凭证。路由注册不能证明业务实现、日志覆盖率或生产部署状态。[早期日志验收](api-full-progress-report.md)仅代表当时批次。

## 2. 保留契约

- 保持方法、路径、参数名与大小写、默认值、分页、排序和权限语义。普通 JSON 响应保留 `code/message/data/request_id`。正文与缩略图成功时传输字节。
- 未登录保留 HTTP 401、`A00200`、`data:null` 和请求 ID。权限不足、资源缺失、版本冲突和锁定分别按各接口的 403、404、409、423 约定处理。新增可选 `reason` 时兼容旧客户端和原始诊断。见[国际化错误契约](../architecture/internationalization.md#2-api-错误与新旧客户端)。
- 写入预演与执行共用校验，预演不提交业务写入或外部副作用。具体支持范围见[预演契约](cli-dry-run-master-plan.md)。遇到提交结果不明，先按操作 ID 或原节点核对，避免重复提交。
- `PATCH /api/v1/nodes` 仍然[只返回兼容成功](../../internal/transport/http/handler/node_mutation.go)，不能用它确认排序已改变。移动和手动插队使用 `PATCH /api/v1/nodes/move/batch`。按名称或时间排序见[目录排序](#目录排序)。

## 3. 当前覆盖范围

| 场景 | 维护时需区分的行为 |
| --- | --- |
| 账号与设备 | [偏好](../architecture/user-preferences.md)按账号与命名空间隔离，空列表和单项缺失分别返回空数组和 404。按 `expectedRevision` 完整替换，冲突为 409。 |
| 资料库 | [访问锁](../architecture/library-access-lock.md)允许所有者查看锁定摘要。内容访问另验授权，`cli-session` 授权可撤销、固定三十分钟。目录结构和库标签有[独立版本](../architecture/node-metadata-query.md#已打开目录的变更检测)。 |
| 元数据 | [只读查询](../architecture/node-metadata-query.md)支持根、单节点、分页子节点和子树搜索，可要求封面 ID。它不修复根目录，也不访问对象存储。[配置写入](../architecture/node-metadata-contract.md)在行锁内核对资料库、目录和更新时间条件。 |
| 标签 | [适用对象策略](../architecture/tag-foundation.md)更新时省略 `targetKinds` 表示保留。搜索以 `node_tag_rel` 为准，旧 `view_meta.tagIds` 仅作兼容。[文件标签](../architecture/library-tags.md)按近期绑定顺序展示，[增量修改](../architecture/node-tag-delta.md)原子增删。 |
| 跨库移动 | [移动](../architecture/node-cross-library-move.md)要求两库写权限，保留节点 ID 并在同一事务迁移子树。重名或跨出选择范围的存储、封面引用会阻止提交。 |
| 存储迁移 | [批量迁移](../architecture/storage-migration-design.md)对共享物理对象去重。其他用户的任务和缺失任务均返回 404，已终止任务再取消返回 409。[分布](../architecture/storage-migration-design.md#节点的存储分布)默认按 provider 统计去重对象，按桶时统计逻辑文件。 |
| 资源监测 | [快照与探针](../architecture/resource-monitor-console.md)允许分布查询失败时保留部分结果，仪表盘和探针分别加载。区分物理去重容量和引用展开容量。仅显式采样会保存快照，预演不落库。 |
| 对象整理 | [单库概览](../architecture/resource-monitor-console.md#35-单库概览)按内容读权限查询。[导出孤立对象](../architecture/resource-monitor-console.md#36-导出一个未关联对象)、[挂载](../architecture/resource-monitor-console.md#37-挂载未关联对象)和[清理](../architecture/resource-monitor-console.md#38-清理已挂载的核对目录)分别处理本地文件、数据库引用与指定存储上的原件。 |

## 4. Go 扩展能力

### 目录排序

- `PATCH /api/v1/nodes/:nodeId/children/sort` 要求资料库写权限。路径填父目录 ID，支持根目录。请求体必填 `libraryId`、`by`（`name`、`createdAt`、`updatedAt`）及 `direction`（`asc`、`desc`）。原漫画排序接口不变。
- 省略 `nodeIds` 时排列事务中读到的全部直接子项。指定时按目录当前顺序传至少两个互异的正整数 ID。显式 `null`、空数组、单项或非法字段返回 400。节点缺失、跨父级、顺序改变或选区内插入其他节点返回 409。选区外增删不妨碍排序。父目录不存在或不属于指定库返回 404。
- 文件和文件夹一起排序。名称含扩展名，忽略大小写，连续数字按数值比较。键相同时保留原顺序。只改 `sort_order`，不保存规则，后续上传仍追加。历史排序号重复且间距不足时允许调整相邻排序号，范围外节点的显示位置不变。仓库提供的迁移保留文件时间，自定义或旧库的无条件 `updated_at` 触发器可能改变这一行为。
- `data` 返回 `libraryId`、`parentId`、参与排序的 `sortedCount` 和显示位置改变的 `changedCount`。预演传 `?dryRun=true`，返回相同结构和 `X-Omniflow-Dry-Run: true`，事务回滚。结果不明时先用 [`of fs ls` 核对](../architecture/cli-minimal-quickstart.md#目录与选区排序)再决定是否重试。见[事务与拒绝测试](../../internal/transport/http/handler/node_children_sort_test.go)和[排序及隔离库测试](../../internal/repository/postgres/impl/node/node_children_sort_test.go)。

### 文件访问与原地保存

- [新建空文件](../architecture/empty-file-create.md)使用 `POST /api/v1/nodes/empty-file`。结果不明时向同一路径的 `/status` 子路径 POST 原请求体核对，禁止按文件名判定、覆盖或删除。
- `directory/link`、`directory/links/batch` 为资料库文件签发同源短时链接。正文 GET、HEAD 支持 Range、ETag 和条件读取。凭证受过期时间和服务进程生命周期限制，访问时复核库权限和锁定版本，重锁后终止在途读取。链接与正文禁止缓存。见[正文测试](../../internal/transport/http/handler/directory_stream_test.go)。
- `files/link` 和 `files/upload` 仅处理公用对象，拒绝资料库命名空间和已登记的资料库对象键。头像只签发和清理本人头像命名空间内未登记到资料库的对象，保留历史外部头像 URL。
- `PUT /api/v1/nodes/:nodeId/content` 保留节点 ID、目录和文件名。首次写入可指定 `storageProvider`，已有绑定沿用原 provider。需要防止覆盖并发修改时走[条件保存](../architecture/conditional-file-write.md)，带 `expectedStorageKey`。
- 节点详情的创建、修改时间来自节点记录。文件位置含 provider 别名、类型、标签、端点、桶和对象键。端点由当前配置提供，密钥不返回。回收站顶层目录用 `storageLocations` 汇总子树。历史类型值迁为别名前先人工核实一对一映射，避免误指存储。

### 直传与重名

- [直传接口](../architecture/upload-direct-design.md)由后端分配存储键。按 init 返回的模式和[分片布局](../../internal/usecase/upload_session_parts.go)上传。超大文件自动增大片长以满足 10,000 片限制，签名不可越界，合并前核验分片编号与 ETag 清单。指定 [`strictParent`](../schema/2026-09-22-upload-strict-parent.sql) 后 init 与 complete 都要求原目录有效，禁止回退到根目录。
- [流式直传](../../internal/usecase/upload_session_stream_test.go)使用 `streaming: true`、`fileSize: 0`、固定父目录和显式存储初始化，结束时按真实大小提交。列片校验通过且合并后 HEAD 长度相符，才将真实字节数与节点回执一起保存。
- complete 按 `clientOperationId` 认领，节点和回执同事务提交。提交超时先查询 status，未命中、跨账号、过期或在途返回 `unknown`，不能推断未提交。命中回执后还要通过当前读权限检查。回执是提交时快照，保留七天。见[状态测试](../../internal/usecase/upload_session_status_test.go)。
- [可见名称](../schema/2026-05-03-node-visible-name-and-storage-provider.sql)包含文件扩展名。同目录可并存 `demo.txt` 和 `demo.md`。默认重名返回 409，保留“同一目录下已存在同名节点”和可选 `NODE_NAME_CONFLICT`。自动改名只给主体追加序号，上传替换保留同名同后缀文件 ID，未命中则新建。手动移动和改名遇冲突仍返回 409。

### 归档与预览

- [归档卡片](../../internal/repository/postgres/impl/node/node_archive.go)在数据库分页。漫画和视频只把直属同类子归档作为合集，不递归展开。音频、ASMR 子归档不作为上级合集。
- 音视频单元使用目录内首个同类媒体、首图及字幕或歌词计数，兼容旧直属媒体文件。固有时长缺失时后台探测，视频可暂用同一媒体的播放器时长。续播位置和更新时间见[节点元数据](../architecture/node-metadata-contract.md)。
- [缩略图](../architecture/gallery-thumbnail-contract.md)按节点、对象版本和规格复用有界缓存，网格裁为方图，封面保持比例。

## 5. 建议持续回归

变更涉及搜索时覆盖空关键词、标签 ANY/ALL 和分页截断。移动与排序覆盖自指和间隔重排。根目录覆盖坏父引用修复。头像覆盖 MIME、后缀和签名时效。书签导入覆盖排序与预演。

## 6. 维护规则

路由增减由测试生成清单。兼容语义变化时更新对应专题，涉及多个模块的约束在这里留入口。

## 内部节点复制补充（2026-09-10）

[节点复制](../architecture/node-copy-contract.md)生成独立对象。跨库要求源库读权限和目标库写权限，目录需显式递归。后台任务凭 `operationId` 查询进度与回执，预演不创建任务。

## 条件批量改名补充（2026-09-22）

[条件批量改名](../architecture/node-conditional-rename.md)以同库至多 50 个普通文件的旧值快照为条件，原子提交。回执表与可见名称唯一索引需先迁移。提交不明确时用同一操作 ID 核对。
