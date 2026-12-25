# OmniFlow CLI 快速使用

示例中的库和节点 ID 是占位值。验证前用 `of lib ls` 核对实际顺序，禁止使用首库。受保护库需要桌面授权。按[预演支持范围](../progress/cli-dry-run-master-plan.md)判断副作用，`upload file` 直接上传，不支持预演。

资料库标签：

```bash
of tag ls --library-id 3 --keyword 日语 --limit 20 --json
of tag create --library-id 3 --name 日语 --dimension language --dry-run --json
of tag update --library-id 3 --id 12 --description '作品内容语言' --dry-run --json
of tag rm --library-id 3 --id 12 --dry-run --json
```

查询按服务端游标分页，续页传 `--cursor <nextCursor>` 并保留筛选条件；不自动拉完整词表。`update` 仅修改指定字段，标签适用于库内文件、目录和作品，不需要传 ASMR/漫画等资源分类。以上 ID 仅为示例，验证使用非首个资料库。

按 ID 查看资料库摘要、列出该库已创建的七色预设，以及批量读取节点的文件标签：

```bash
of lib get --library-id 3 --json
of tag ls --library-id 3 --usage file_label --presets-only --json
of tag badges --library-id 3 --node-ids 12,15 --json
```

`tag badges` 按最近绑定的顺序返回色点。单个节点可用 `of fs tags --library-id 3 --node-id 12 --usage content --json` 单独查看内容标签。

CLI 对资料库的修改会同步到已打开的目录树。排查刷新问题时，用 `of lib tree-revision --library-id 3 --json` 分别查看目录和标签版本。脚本只需比较前后两个版本字符串是否相同。

批量改名：`of fs rename-batch --library-id 3 --operation-id <uuid> --file proposal.json --dry-run --json`；回执核对：`of fs rename-status --library-id 3 --operation-id <uuid> --json`。proposal.json 保存完整旧值和新主体名的 items 数组；详见 [条件批量改名契约](node-conditional-rename.md)。

给定一个文件或目录，先用 `tag ls` 查看直接绑定的名称、颜色和 ID，再用 `fs tags-update` 增删。按标签反查文件时，`ALL` 要求同时具备指定标签，`ANY` 匹配其中任一个。下例的 ID 来自 Win 测试库。

```bash
of tag ls --library-id 3 --path '/测试/目录树缩进/01 浅分支/浅层对照.md' --usage file_label --json
of fs tags-update --library-id 3 --path '/测试/测试说明.md' --add-tag-ids 6 --dry-run --json
of fs browse --library-id 3 --mode search --tag-ids 6,14 --tag-match-mode ALL --json
```

查询或修改绑定支持 `--node-id` 或 `--path`。查看侧栏快捷色点时，前七项的排列属于桌面端本机偏好。命令行的 `tag update --sort-order` 修改库标签定义上的排序字段。见[节点标签增量契约](node-tag-delta.md)。

## 受保护资料库的临时授权

在已登记设备的 Mac 上使用同一服务和账号登录 OmniFlow 和 CLI。运行以下命令后，核对桌面弹窗中的六位码，并按系统提示验证。

```bash
of lib session --library-id 3
```

在同一前台会话内逐行输入命令。包含空格的路径可使用 JSON 字符串数组，示例如下。

```text
lib tree-revision --library-id 3 --json
["fs","path","resolve","--library-id","3","--path","/测试/含 空格"]
exit
```

要检查一个未关联文件节点的存储对象，在会话中输入 `storage recover-image --library-id 3 --provider local-minio --output-dir /path/to/downloads --json`。没有合适的图片时，可改用 `storage recover-file` 导出一个二进制文件。输出目录须已存在。结果文件名使用存储对象 ID，例如 `recovered-76.png`。`--dry-run` 读取并检查同一份内容，只返回预计写入的位置和字节数。

要在资料库根目录整理各存储上的未关联对象，在会话中输入 `storage attach-orphans --library-id 3 --folder-name 待整理 --dry-run --json`。预演会返回可挂载文件数、总字节数和跳过数。去掉 `--dry-run` 会建立目录和文件引用，文件内容留在原存储桶。

核对挂载目录后，可用 `storage cleanup-mounted --library-id 3 --folder-id 100 --delete-bytes-from local-minio --keep-bytes-from win-minio --dry-run --json` 预演。确认返回的数量和存储策略后，将 `--dry-run` 换成 `--plan <预演返回的散列>` 执行。如执行中断，请用原目录 ID 和相同的别名重新预演，核对待处理数量和计划。

授权仅供该会话读写指定资料库，最长 30 分钟。输入 `exit`、结束标准输入、按 Ctrl+C 或在桌面撤销都会结束授权。脚本可逐行写入标准输入，输出沿用各命令原有格式，确认码和会话提示写入标准错误。

## 分页浏览与搜索元数据

下面的 `3` 仅为示例，测试须换成非第一个资料库的实际 ID：

```bash
of fs browse --library-id 3 --mode root --json
of fs browse --library-id 3 --mode children --limit 20 --json
of fs browse --library-id 3 --mode search --keyword 音乐 --node-type dir --json
of fs browse --library-id 3 --mode node --node-id 88 --include-covers --json
```

`--include-covers` 返回媒体的候选封面 `coverNodeIds`，视频目录还可返回最近列表的有序候选 `previewCoverNodeIds` 和首播视频 `previewVideoNodeId`。子目录传 `--parent-id`；子树搜索传 `--ancestor-id`。响应 `hasMore=true` 时保留筛选条件并传 `--cursor <nextCursor>` 续页。元数据可读不代表对象存储在线；规范路径和安全字段见 [查询契约](node-metadata-query.md)。

该 CLI 放在同仓库，目标是最小可用：

- 支持登录态管理（本地配置）
- 支持基础健康检查
- 支持资料库列表
- 支持文件树查询（children/search）
- 支持文件树基础写操作（mkdir/create-file/rename/mv/rm）与回收站管理
- 支持浏览器文件映射管理（list/resolve/create/update/delete）
- 支持资源监测样本采集

## 1. 构建

```bash
# 在 omniflow-go 项目根目录运行
GOCACHE=/tmp/go-build go build -o ./bin/of ./cmd/cli
```

## 2. 可用命令

使用 `OMNIFLOW_LANG=en-US of help fs read --examples` 查看英语帮助，使用 `OMNIFLOW_LANG=zh-CN` 切回简体中文。切换语言后可使用原命令、参数和路径，`--json` 继续提供同一机器输出。

```bash
./bin/of --help
./bin/of config show
./bin/of health
./bin/of auth login --username demo --password-stdin < /path/to/password-file
./bin/of auth status
./bin/of auth whoami
./bin/of auth logout
./bin/of lib ls --size 20
./bin/of help fs mkdir --examples
./bin/of fs mkdir --library-id <id> --name <name> [--parent-id <id>|--parent-path </a/b>] [--conflict-policy <error|auto_rename>]
./bin/of fs rename --node-id <id> --name <new_name>
# 同时设置文件扩展名，传入空字符串可清除扩展名
of fs rename --node-id <id> --name <new_name> --ext png --dry-run
./bin/of help fs configure --examples
./bin/of fs configure --node-id <id> [--library-id <id>] [--expected-updated-at <timestamp>] [--require-directory] [--built-in-type <type>] [--archive-mode <0|1>] [--view-meta <json>] [--dry-run] [--json]
./bin/of fs mv --library-id <id> (--node-id <id>|--node-path </a/b>) [--target-library-id <id>] (--new-parent-id <id>|--new-parent-path </a/b>) [--before-node-id <id>] [--name <new_name>]
./bin/of fs rm --library-id <id> (--node-id <id>|--path </a/b>)
./bin/of fs ls --library-id <id> --node-id <id>
./bin/of fs sort --library-id <id> (--parent-id <id>|--parent-path </a/b>) --by <name|createdAt|updatedAt> [--direction asc|desc] [--node-ids <list>] [--dry-run] [--json]
./bin/of fs search --library-id <id> --keyword <kw> --limit 20
./bin/of help fs archive batch-set-built-in-type --examples
./bin/of fs archive batch-set-built-in-type --node-id <id> [--dry-run] [--json]
./bin/of fs recycle ls --library-id <id>
./bin/of fs recycle clear --library-id <id> [--dry-run] [--json]
./bin/of fs recycle restore --library-id <id> --node-id <id>
./bin/of fs recycle hard --library-id <id> --node-id <id>
./bin/of fs path resolve --library-id <id> --path </docs/ch1>
./bin/of browser-map ls
./bin/of browser-map resolve --ext <ext>
./bin/of browser-map create --ext <ext> --url <url> [--dry-run] [--json]
./bin/of browser-map update --id <id> --ext <ext> --url <url> [--dry-run] [--json]
./bin/of browser-map rm --id <id> [--dry-run] [--json]
./bin/of browser-bookmark tree [--json]
./bin/of browser-bookmark match --url <url> [--json]
./bin/of browser-bookmark import --file <path> [--source <label>] [--dry-run] [--json]
./bin/of browser-bookmark create --title <title> [--kind <url|folder>] [--url <url>] [--dry-run] [--json]
./bin/of browser-bookmark update --id <id> [--title <title>] [--url <url>] [--icon-url <url>] [--clear-icon] [--dry-run] [--json]
./bin/of browser-bookmark move --id <id> [--parent-id <id>] [--before-id <id>|--after-id <id>] [--dry-run] [--json]
./bin/of browser-bookmark rm --id <id> [--dry-run] [--json]
./bin/of upload file --library-id <id> --file <path> [--parent-id <id>] [--storage-provider <id>] [--conflict-policy <error|auto_rename|replace>] [--content-type <type>] [--json]
./bin/of upload file --library-id <id> --parent-id <id> --storage-provider <alias> --stdin --name <fileName> [--json]
./bin/of storage migrate --library-id <id> (--node-id <id>|--node-ids <id,id,...>) --target-provider <alias> [--dry-run] [--json]
./bin/of storage distribution --library-id <id> --node-id <id> [--group-by provider|bucket] [--json]
./bin/of storage migration ls [--library-id <id>] [--status running,pending] [--limit <n>] [--json]
./bin/of storage migration status --task-id <id> [--items] [--json]
./bin/of storage migration cancel --task-id <id> [--dry-run] [--json]
./bin/of resource-monitor overview --library-id <id> [--json]
./bin/of resource-monitor sample [--library-id <id>] [--dry-run] [--json]
```

`--stdin` 从标准输入按片读取，需明确指定目录和存储。正常 EOF 时提交，空流或读取异常时取消。CLI 无法仅从管道 EOF 判断上游程序是否成功退出。

上传 complete 遇到网络错误、限流或服务端 `5xx` 时，CLI 会先用本次稳定 operation ID 查询服务端完成状态。若仍无法确认，CLI 会输出 operation ID 并保留上传会话，不会自动 abort 或再次上传。

支持 `--json` 的命令会输出结构化结果，便于脚本和 AI 调用。

`fs configure` 用于配置资源类型、归档模式或准备可重复的 viewer 测试夹具。可选 `--library-id`、`--require-directory` 限定目标，`--expected-updated-at` 原样传入 browse 元数据的时间戳（保留微秒），陈旧状态返回 `409`。三个可配置字段至少提供一个；未提供的字段保持原值，`--view-meta` 必须是 JSON 对象。建议先执行 `--dry-run --json`，确认后再去掉 `--dry-run` 真实写入。

`fs mkdir` 的 `--conflict-policy` 与后端节点创建一致：

- 省略或 `error`：同目录重名时返回 `409`
- `auto_rename`：自动改名为 `name`、`name (1)`、`name (2)`

## 3. 本地会话文件

`--password-stdin` 读取标准输入的第一行密码，支持文件重定向和管道。也可以通过 `--password <value>` 传入密码，两种方式互斥。

CLI 会把登录会话写到：

`~/.omniflow/cli.json`

字段：

- `baseUrl`
- `username`
- `token`

可通过环境变量覆盖：

- `OMNIFLOW_BASE_URL`
- `OMNIFLOW_USERNAME`
- `OMNIFLOW_TOKEN`

## 目录与选区排序

`fs sort` 只排列当前目录的一层，之后新增的文件和文件夹仍追加到末尾。先用 `fs ls` 核对顺序。假设目录 9 中依次有 8、13、10、12、15 五项，下面的预演只按名称排列中间三项，首尾两项保持原位。

```bash
of fs ls --library-id 3 --node-id 9 --json
of fs sort --library-id 3 --parent-id 9 --by name --node-ids 13,10,12 --dry-run --json
```

`--node-ids` 需按当前目录顺序列出至少两个同级连续项的 ID。省略这个参数会排列全部直接子项。可按名称 `name`、创建时间 `createdAt` 或修改时间 `updatedAt` 排列，默认升序 `asc`。例如按创建时间从新到旧排列整个目录，可以用库内路径指定目录。

```bash
of fs sort --library-id 3 --parent-path '/测试/图片' --by createdAt --direction desc --dry-run --json
```

结果包含 `libraryId`、`parentId`、参与排序的项数 `sortedCount` 与位置改变的项数 `changedCount`。确认后去掉 `--dry-run` 执行，再用 `fs ls` 核对顺序。收到 HTTP 409 时，先重新列出目录并选择连续项。请求结果不明时也请先核对当前顺序，避免直接重试。

## 新建空文件与查回

先核对目标资料库、父目录 ID 和存储别名。每次新建只运行一次 `of fs create-id`，离线生成操作号。普通输出可直接保存，`--json` 输出字段为 `clientOperationId`。请把操作号、服务端、账号和原参数一起保留到结果确认，CLI 不会在重启后自动续发。

```bash
operation_id="$(of fs create-id)"
printf '%s\n' "$operation_id"
of fs create-file --library-id 3 --parent-id 9 --name notes.md --storage-provider local-minio --operation-id "$operation_id" --dry-run --json
```

`--name` 填完整文件名。后缀拆分与桌面端一致，`.env` 保留原名，`draft.v1.MD` 拆成 `draft.v1` 与 `MD`。新建空文本文件采用 `text/plain; charset=utf-8`，同名会报冲突。预演只验证，成功返回 `state=validated`。确认后用原操作号执行。若中断或未确认结果，请先执行下方查询命令。

```bash
of fs create-file --library-id 3 --parent-id 9 --name notes.md --storage-provider local-minio --operation-id "$operation_id" --json
of fs create-status --library-id 3 --parent-id 9 --name notes.md --storage-provider local-minio --operation-id "$operation_id" --json
```

两条命令都可显式指定同一 `--base-url`。查询成功退出只表示取到了状态。脚本应同时检查 `state` 和 `replayed`。

- `committed` 表示这次创建已提交。首次执行返回 `replayed=false`，已提交操作的重放和查回返回 `true`。回执中的 `node` 是创建时快照，之后可能已改写、移动或回收。需要当前文本时，请用 `of fs read --library-id 3 --node-id <回执中的节点ID> --json` 单独核对。
- `uncommitted` 仅表示查询时尚无回执。查询可能先于在途请求。再次核对仍无记录且需要重试时，沿用原账号、服务端、操作号和所有参数执行。禁止换号重投，也不要凭同名节点判断归属。
- `unknown` 表示已超出安全重试窗口且查不到回执。请停止重试并人工核对。首次提交的操作号有效期为 24 小时，服务端允许时钟快 5 分钟，已提交回执按 7 天保留。操作号不能替代授权，跨账号或切换服务端后不能据此认领原操作。

执行超时、中断、响应异常或服务端错误时，CLI 至多用原客户端再查询一次。仍未确认时以非零状态退出，诊断和原操作号写入标准错误，`--json` 的标准输出留空。已撤销授权时停止核对。旧服务缺少专用接口时直接报错，CLI 不会自动重建、写空内容或删除节点。

## 读取与保存库内文本

按资料库内的逻辑路径读取 Markdown，或按节点 ID 取得 JSON。

```bash
of fs read --library-id 3 --path '/文档/说明.md'
of fs read --library-id 3 --node-id 9 --json
```

默认输出原文，可用 shell 重定向保存。每个文件最多 8 MiB，使用 UTF-8 编码。既有资料库权限与对象存储可用性同样适用于读取。

`of fs path resolve --library-id 3 --path '/文档/说明.md' --json` 可以查看节点 ID。它与 `fs mv`、`fs rm` 的路径参数也兼容旧的文件主体名。每段路径必须唯一，例如目录中同时有 `说明.txt` 和 `说明.md` 时，输入 `说明` 会报告歧义。如果输入恰好是一个节点的显示名和另一个节点的主体名，也会报告歧义，此时可用 `fs ls` 核对后按节点 ID 操作。

移动时可用 `--target-library-id` 指定目标库，目标路径按该库解析。通过 `--dry-run --json` 可核对将迁出的全部节点 ID。见[跨仓库移动](node-cross-library-move.md)。

复制时，`--library-id` 指定源库。源节点和目标目录可以分别按 ID 或库内路径选择。跨库时加 `--target-library-id`，目标路径 `/` 表示该库根目录。

```bash
of fs cp --library-id 3 --node-id 9 --parent-id 10 --name copy.txt --dry-run --json
of fs cp --library-id 3 --node-path '/文档/说明.md' --target-library-id 4 --parent-path '/收件箱' --dry-run --json
```

去掉 `--dry-run` 执行复制。复制目录加 `--recursive`，同名时可选 `--conflict-policy auto_rename`。普通 CLI 登录会话访问受保护库时会收到 HTTP 423。详见[复制契约](node-copy-contract.md)。

耗时复制加 `--async` 返回操作 ID。传输中心只显示慢任务和失败任务，CLI 可用 `of fs copy-tasks --visible-only --json` 查看同一列表，或用 `--operation-id <uuid>` 核对单项。要安全重放，请在 `fs cp` 上使用原操作 ID 和相同参数。

`of fs write --library-id 3 --node-id 9 --file ./notes.txt --dry-run --json` 验证已有文件的文本保存，去掉 `--dry-run` 执行。可选 `--expected-storage-key` 提供版本条件；详见 [条件写入契约](conditional-file-write.md)。
