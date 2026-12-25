# OmniFlow CLI 开发规范

`of lib ls` 和 `of lib get` 可查看资料库保护状态。在登记设备的 Mac 上运行 `of lib session --library-id <id>`，核对两端六位码并通过系统验证，即可在前台会话内执行常规资料库命令。授权范围是所选资料库，可读写，最长 30 分钟。输入 `exit`、关闭终端或桌面撤销均会结束会话。普通 CLI 进程仍遵循资料库锁。见 [资料库访问锁](../../docs/architecture/library-access-lock.md)。

`of lib tree-revision --library-id 3 --json` 读取目录树和文件标签的变更版本。CLI 写入成功后，打开该库的桌面端会自动检查并刷新对应内容。

`of fs read --library-id <id> (--node-id <id>|--path </目录/说明.md>)` 通过当前会话读取最多 8 MiB 的 UTF-8 文本。默认 stdout 保留文件的空白和换行，`--json` 输出 `libraryId`、`nodeId` 和 `content`。路径使用库内的显示文件名（含扩展名）。

库标签定义使用 `of tag ls|create|update|rm --library-id <id>`。`tag ls` 支持服务端 `--keyword`、`--dimension`、`--usage content|file_label`、`--presets-only`、`--ids`、`--node-id`、`--enabled` 和 `--limit/--cursor`，每次只取一页。创建预设示例为 `of tag create --library-id 3 --name 红色 --color '#DE413B' --usage file_label --preset-key red --dry-run`。写操作支持 `--dry-run`。`update` 只发送显式字段，空说明可用 `--description ''` 清除，停用可用 `--enabled 0`。所有命令支持 `--json`，完整参数见 `of help tag <action>`。

节点标签使用 `of fs tags/tags-update`，读取时可指定 `--usage`。`of tag badges --library-id 3 --node-ids 12,15 --json` 批量返回文件标签色点，每个节点的色点按最近绑定顺序排列。`of lib get --library-id 3 --json` 读取资料库摘要。

`of fs rename --node-id <id> --name <主体名> [--ext <后缀>]` 可单独调整文件扩展名。省略 `--ext` 时保留当前扩展名。

`of fs mv --library-id 3 --node-id <id> --target-library-id 4 --new-parent-path /测试 --dry-run --json` 预演跨库移动并返回全部迁出节点 ID。见[跨仓库移动](../../docs/architecture/node-cross-library-move.md)。

`of fs sort --library-id 3 --parent-id 9 --by name --node-ids 13,10,12 --dry-run --json` 预演连续选区的一次性排序。省略 `--node-ids` 时对目录全部直接子项排序。CLI 通过 `PATCH /api/v1/nodes/:nodeId/children/sort` 调用与目录树相同的写入和预演逻辑。参见[选区与结果核对](../../docs/architecture/cli-minimal-quickstart.md#目录与选区排序)。

`fs path resolve`、`fs mv`、`fs rm` 按文件显示名或历史存储名称逐段匹配。输入同时命中多个节点时返回歧义错误，调用方可以用 `fs ls` 核对后改用节点 ID。

`of fs rename-batch --library-id 3 --operation-id <uuid> --file proposal.json --dry-run --json` 对明确旧值快照批量改名；文件为 items 数组。提交不明时使用 `of fs rename-status --library-id 3 --operation-id <uuid> --json` 查询持久回执，不能把 not_found 当作无在途操作。详见 [条件批量改名](../../docs/architecture/node-conditional-rename.md)。

批量改名的人读错误以当前语言显示阶段和重试提示，并给出操作 ID 及 API 返回的请求编号。`--json` 保留原有失败诊断，方便按既有格式处理。

`of tag ls` 可用 `--node-id` 或 `--path` 查看一个文件或目录的标签名称和属性。`of fs tags` 查询直接绑定的 ID，`of fs tags-update` 按 ID 增删绑定并支持 `--dry-run`。这两个命令要求 `--library-id`，并在 `--node-id` 和 `--path` 中选一项。路径采用库中显示的完整文件名。见[节点标签增量契约](../../docs/architecture/node-tag-delta.md)。

只读资料库目录查询使用 `of fs browse`，支持 `--mode root|children|search|node`、`--node-id`、`--parent-id`、`--ancestor-id`、`--keyword`、`--node-type`、`--tag-ids`、`--tag-match-mode`、`--include-covers`、`--limit`、`--cursor`、`--base-url` 和 `--json`。必须传 `--library-id`；详情见 [元数据查询契约](../../docs/architecture/node-metadata-query.md)。不修改原 `fs ls/search` 行为。

本目录存放 CLI 入口。当前 CLI 采用“薄入口 + 传输层命令实现”的结构：

- 入口：`cmd/cli/main.go`
- 命令实现：`internal/transport/cli/*.go`
- 网络访问：`internal/transport/cli/client.go`
- 本地会话：`internal/transport/cli/config.go`
- Agent 作战手册：`docs/architecture/cli-agent-development-playbook.md`

## 1. 设计目标

- 长期可维护：命令按子域拆文件，不在单文件堆积所有逻辑。
- 行为一致：CLI 调用同一套 HTTP API，复用后端 `code/message/data/request_id` 契约。
- 自动化前先核对命令帮助。受保护库的 [lib session](../../docs/architecture/cli-minimal-quickstart.md#受保护资料库的临时授权) 需要桌面确认，授权后才能在会话内批量执行。可用选项按命令区分。

## 2. 目录与职责

- `cmd/cli/main.go`
  - 仅做进程入口，不放业务逻辑。
- `internal/transport/cli/app.go`
  - 命令树、路由分发、帮助信息。
- `internal/transport/cli/command_*.go`
  - 各子命令实现（auth/lib/fs/browser-map/browser-bookmark/config/health）。
- `internal/transport/cli/helpers.go`
  - 通用输出、flag 解析、会话检查与通用解析工具。
- `internal/transport/cli/client.go`
  - HTTP 请求封装、鉴权头注入、响应壳解析、错误映射。
- `internal/transport/cli/config.go`
  - `~/.omniflow/cli.json` 读写与环境变量覆盖。

## 3. 命令设计约定

- 子命令优先：`of <domain> <action>`，例如 `of auth login`。
- 参数命名统一使用 kebab-case：`--library-id`、`--base-url`。
- 对脚本友好的输出：
  - 人类可读模式：简洁单行文本。
  - 机器可读模式：`--json` 输出结构化 JSON。
- 鉴权命令必须复用本地会话逻辑，不重复读写 token 文件。
- 帮助信息采用渐进式披露：
  - `of help <domain>` 看命令域列表。
  - `of help <domain> <command>` 看 usage + flags。
  - `of help <domain> <command> --examples` 看完整示例。
- 文件系统命令分层组织：
  - 节点操作：`mkdir` / `create-id` / `create-file` / `create-status` / `rename` / `configure` / `mv` / `rm`
  - 归档操作：`archive batch-set-built-in-type`
  - 回收站操作：`recycle ls|clear|restore|hard`
  - 路径工具：`path resolve`
- 浏览器书签命令支持结构化导入：`browser-bookmark import --file <path> [--dry-run] [--json]`
- 上传命令直传 MinIO：`of upload file --library-id <id> --file <path> [--parent-id <id>] [--storage-provider <id>] [--conflict-policy <error|auto_rename|replace>]`
  - 标准输入使用 `of upload file --library-id <id> --parent-id <id> --storage-provider <id> --stdin --name <fileName>`，此时省略 `--file`。按片串行上传，最多缓存一片，片长上限 256 MiB。正常 EOF 触发提交，空流或读取错误会取消上传。管道的 EOF 无法区分上游进程的退出码。
  - 走与前端相同的 7 端点流程（`/api/v1/upload/{init,parts/sign,complete,...}`）。
  - complete 使用稳定 operation ID；网络错误或 `5xx` 后先查询 `/api/v1/upload/complete/status`，仍不明确时保留 session 并报告 operation ID，不自动 abort。
  - 按服务端返回的片长和片数上传。每片 PUT 连续 60 秒无上传进展或未等到存储确认即超时，有持续进展时不限总耗时。遇到超时、其他传输错误、408、429 或 5xx 时，仅对失败的 PUT 重新签名并重传，最多重试两次。提交前发现文件大小或修改时间变化会取消上传。
  - SIGINT/SIGTERM 在传输阶段会取消在途分片并等待收尾，再尝试 `DELETE /api/v1/upload/:uploadId`。进入 complete 后若无法确认结果则先核对状态，不并发取消。
  - 详见 `docs/architecture/upload-direct-design.md`。
- 存储迁移命令把节点子树下的 `storage_objects` 物理对象搬到目标 provider，节点元数据保持不变：
  - `of storage recover-image --library-id <id> --output-dir <dir> [--provider <alias>] [--dry-run] [--json]` 从未关联节点的存储对象导出一张最多 8 MiB 的图片。`recover-file` 用相同参数导出一个小文件，使用 `.bin` 后缀。导出使用资料库访问授权，写入新文件，保留同名文件。`--json` 返回本机路径、存储对象 ID、字节数与 dry-run 状态。
  - `of storage attach-orphans --library-id <id> --folder-name <name> [--dry-run] [--json]` 将本库各存储中未关联的对象挂到一个新的顶层文件夹。CLI 仅返回文件夹 ID 和数量、字节数。
  - `of storage cleanup-mounted --library-id <id> --folder-id <id> --delete-bytes-from <alias> --keep-bytes-from <alias> (--dry-run | --plan <hash>) [--json]` 清理已核对的挂载目录。预演会返回文件数、存储记录数、各存储的对象数及用于执行的计划散列。
  - `of storage migrate --library-id <id> (--node-id <id>|--node-ids <id,id,...>) --target-provider <alias> [--dry-run] [--json]` 支持单节点和批量迁移。批量列表可混合文件与文件夹，重叠子树及共享的物理对象只规划一次。`--dry-run` 返回计划对象数与字节数，实际提交后从 `tasks` 获取已创建的任务。
  - `of storage distribution --library-id <id> --node-id <id> [--group-by provider|bucket] [--json]`：默认按 provider 统计去重对象数与字节数。选择 `bucket` 时按实际 provider 和桶统计逻辑文件数、已知字节数和缺失大小的文件数。顶层 `subfolderCount` 统计各层级的有效子文件夹，排除起点本身。旧服务缺少此字段时，CLI 也省略该值。
  - `of storage migration ls [--library-id <id>] [--status running,pending] [--limit <n>] [--json]`：列举当前 actor 的迁移任务。
  - `of storage migration status --task-id <id> [--items] [--json]`：单任务详情；`--items` 同时拉子项列表。
  - `of storage migration cancel --task-id <id> [--dry-run] [--json]`：取消任务（已运行子项保留，pending 子项被 worker 抢到时立刻 skipped）。
  - 与 Web UI 共用迁移相关端点，详见 `docs/architecture/storage-migration-design.md`。
- 资源监测命令用于采集控制台历史样本：
  - `of resource-monitor overview --library-id <id> [--json]`：查看该库各桶的去重字节、占比、可见文件数及连通状态。
  - `of resource-monitor sample [--library-id <id>] [--dry-run] [--json]`：显式采集全局或资料库范围的资源监测样本。`--dry-run` 返回预览但不写入 `resource_monitor_samples`。
- 路径演进策略：写命令保持 `id` 参数兼容，同时逐步增加 `path` 参数入口。

`of fs configure` 用于非交互配置资源类型、归档模式和 viewer 测试夹具：

```bash
of fs configure --node-id 123 --built-in-type COMIC --archive-mode 1 \
  --view-meta '{"pageMode":"double"}' --dry-run --json
```

- `--built-in-type`、`--archive-mode`、`--view-meta` 至少提供一项。
- 未提供的字段不会出现在请求体中，不会覆盖节点现值。
- `--archive-mode` 只接受 `0` 或 `1`；`--view-meta` 必须是合法 JSON 对象，空字符串、数组和 `null` 都会失败。
- 可选 `--library-id <id>` 限定目标库，`--require-directory` 拒绝文件目标。
- 可选 `--expected-updated-at <timestamp>` 原样传入 `fs browse --mode node --json` 的 `updatedAt`（保留微秒），陈旧状态返回 `409`；省略时维持旧调用方式。
- 设置 `DEF` 自动关闭归档；显式 `DEF + archive-mode=1`、文件归档和未知类型会失败。目录根没有额外限制。
- 写入前可先用 `--dry-run` 运行同一校验链路；条件与写入在节点行锁内完成，dry-run 回滚且不预热封面。详见 [节点元数据契约](../../docs/architecture/node-metadata-contract.md)。

## 4. 错误与退出码约定

`OMNIFLOW_LANG=zh-CN` 或 `OMNIFLOW_LANG=en-US` 可临时指定 CLI 语言。CLI 在启动时依次读取 `OMNIFLOW_LANG`、`LC_ALL`、`LC_MESSAGES`、`LANG` 的首个非空值。帮助、操作摘要和已知业务提示从随二进制打包的目录读取。脚本应使用 `--json`，其字段、失败诊断和退出码沿用既有契约。原始文件和命令示例保持原样。见 [后端国际化规范](../../docs/architecture/internationalization.md#3-cli-语言与输出边界)。

- 成功退出码：`0`
- 失败退出码：`1`
- 错误输出统一写入 stderr，格式：`error: <message>`
- 人读 API 错误保留操作阶段、操作 ID、业务码、HTTP 状态和可用的请求 ID。未知原因保留原始服务端诊断。启用 `--json` 时，stderr 继续使用原有 API message/code 和错误格式。
- 命令不接受未声明的位置参数，出现多余参数应直接失败。
- `of auth status` 在未登录态会返回非零退出码，便于脚本判断。

## 5. 配置与安全约定

`of auth login --username demo --password-stdin` 从标准输入读取一行密码，适用于凭据管理器或脚本通过管道登录。`--password <value>` 与 `--password-stdin` 二选一，空密码会报错。

- 默认地址：`http://127.0.0.1:8850`
- 本地会话文件：`~/.omniflow/cli.json`（权限 0600）
- 配置文件损坏时 CLI 会回落到默认配置，允许用户通过重新登录自恢复。
- 支持环境变量覆盖：
  - `OMNIFLOW_BASE_URL`
  - `OMNIFLOW_USERNAME`
  - `OMNIFLOW_TOKEN`
- 新增敏感字段时必须评估存储安全，不得明文打印到 stdout。

## 6. 开发与验证

在 Go 项目根运行 [tools/check.sh](../../tools/check.sh)。实际选项、帮助及额外位置参数由[命令测试](../../internal/transport/cli/command_contract_test.go)核对，命令组的子命令列表从注册表生成。叶子命令仍需维护用法、翻译和示例，按[预演范围](../../docs/progress/cli-dry-run-master-plan.md)验证 HTTP 与本地副作用。

`of fs mkdir` 当前支持可选 `--conflict-policy <error|auto_rename>`，用于和后端节点创建的重名策略保持一致：

- 省略或 `error`：同目录重名时返回 `409`
- `auto_rename`：自动改成 `name`、`name (1)`、`name (2)`

## 文本内容保存补充

`of fs cp --library-id 3 --node-id 9 --parent-id 10` 在源库内复制。`--target-library-id` 可指定另一个目标库。源节点可用 `--node-path` 替代 `--node-id`，目标目录可用 `--parent-path` 替代 `--parent-id`。例如 `of fs cp --library-id 3 --node-path '/文档/说明.md' --target-library-id 4 --parent-path '/' --dry-run --json` 可预演复制到库 4 的根目录。复制目录需要 `--recursive`。提交结果不明时先检查目标目录。详见[复制契约](../../docs/architecture/node-copy-contract.md)。

后台复制使用 `fs cp --async --json`，也可传 `--operation-id <uuid>` 重放同一操作。用 `fs copy-tasks [--operation-id <uuid>|--visible-only] --json` 查询进度和最终副本。

`of fs create-id` 离线生成一次新建空文件所需的操作号。先保存操作号，再用 `of fs create-file --library-id 3 --parent-id 9 --name notes.md --storage-provider local-minio --operation-id <id> --dry-run --json` 预演，去掉 `--dry-run` 执行。同名会返回冲突。结果未明时，在同一服务端和账号下用 `of fs create-status` 带上原执行参数核对。保留原操作号，勿换号重试。仅 `state=committed` 确认已创建，回执记录创建时的快照。详见[新建空文件与查回](../../docs/architecture/cli-minimal-quickstart.md#新建空文件与查回)。

`of fs write --library-id 3 --node-id 9 --file ./notes.txt --dry-run --json` 验证既有文件保存，去掉 `--dry-run` 执行；`--expected-storage-key` 可指定节点详情中的版本条件。上传本地内容用 `of upload file`。详见 [条件写入契约](../../docs/architecture/conditional-file-write.md)。
