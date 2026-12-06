# CLI 开发计划与进度台账

`storage migrate --node-ids` 支持在同一批次迁移文件和文件夹，返回去重计划与任务列表，提供 dry-run 和 JSON 输出。单节点命令继续使用 `--node-id`。

`storage recover-image` 和 `storage recover-file` 可从已获授权的资料库导出单个未关联节点的小对象到本机。两者按资料库、存储别名和 8 MiB 上限筛选，复用前台会话授权，提供 dry-run 和 JSON 输出。

`storage attach-orphans` 通过元数据将同库各存储的未挂载对象关联到新的顶层文件夹，支持设备授权、dry-run 和汇总 JSON。

`storage cleanup-mounted` 支持核对目录清理预演、按计划执行和中断后核对，复用资料库授权。

`lib session` 已接入 macOS 桌面系统验证。CLI 在前台进程内复用单库临时读写授权，命令、退出方式与脚本输入约定见[最小使用文档](../architecture/cli-minimal-quickstart.md#受保护资料库的临时授权)。

B0 已接入双语帮助、主要操作摘要和业务失败提示。异步复制与上传保留错误阶段、操作 ID 及可用的请求 ID。未知原因显示通用操作提示并保留诊断。命令语法、`--json`、`fs read` 原文及退出码按既有契约。按 [后端国际化规范](../architecture/internationalization.md) 维护两套嵌入式消息目录。

`lib tree-revision` 可以查看指定资料库的目录和标签变更版本，方便核对 CLI 写入后桌面端的刷新。

`fs browse --include-covers --json` 可查看内置目录的有序 `coverNodeIds`。见 [节点元数据查询契约](../architecture/node-metadata-query.md)。

2026-10-02：新增 `of tag ls/create/update/rm`，要求显式资料库；词表搜索为服务端游标分页，更新只发送用户提供的字段，写命令透传 dry-run，节点增删继续复用 `of fs tags-update`。参数与请求契约覆盖分页、局部更新、禁用值、错误参数及无自动重试。

新增 `fs rename-batch` / `fs rename-status`，支持 1～50 个同库普通文件的条件原子改名、dry-run 和持久回执查询，见 [条件批量改名](../architecture/node-conditional-rename.md)。

`fs tags`、`fs tags-update` 和 `tag ls` 可按节点 ID 或库内完整显示路径操作文件与目录。分别用于查询绑定、原子增删及查看标签属性。见[节点标签增量契约](../architecture/node-tag-delta.md)。

`tag ls/create` 支持文件标签用途和七色预设，`tag badges` 批量读取节点色点，`fs tags --usage` 按用途读节点标签，`lib get` 按 ID 读取资料库摘要。详见 [资料库标签契约](../architecture/library-tags.md)。

更新时间：2026-08-04
状态：M1-M4 已完成，M5 路径体验层进行中

关联文档：

- `cmd/cli/README.md`：CLI 开发规范
- `docs/architecture/cli-agent-development-playbook.md`：Agent 执行手册
- `docs/architecture/cli-minimal-quickstart.md`：CLI 快速使用
- `docs/progress/cli-dry-run-master-plan.md`：dry-run 契约

## 1. 当前结论

`fs configure` 已提供可选资料库、精确更新时间和仅目录条件，节点配置与 dry-run 在同一行锁事务中校验；`fs browse` 返回 `builtInType/archiveMode`。见 [节点元数据契约](../architecture/node-metadata-contract.md)。

`of` CLI 已从最小可用进入持续扩展阶段。当前重点不是重做框架，而是在保持命令契约稳定的前提下补齐路径体验、发布安装和未来知识库命令域。

## 2. 里程碑

| 里程碑 | 内容 | 状态 | 当前结论 |
|---|---|---|---|
| M1 | CLI 基础框架 | 已完成 | 薄入口、命令树、模块拆分已落地 |
| M2 | 最小可用命令 | 已完成 | health/auth/lib/fs/browser/config 可用 |
| M3 | CLI 契约加固 | 已完成 | 退出码、参数严格、help、配置恢复已收口 |
| M4 | 文件系统写操作（含单文件 `rename --ext`） | 已完成 | mkdir/rename/configure/mv/rm/recycle 已支持，mkdir 已补 `--conflict-policy` |
| M5 | 路径体验层 | 进行中 | `fs path resolve`、`mv`、`rm` 支持带后缀的显示名和唯一主体名，拒绝歧义路径 |
| M6 | 发布与安装 | 待开始 | version、goreleaser、多平台分发未开始 |
| M7 | RAG 命令域 | 待开始 | `kb ingest/search/reindex` 未开始 |

## 3. 命令域覆盖

| 命令域 | 覆盖情况 |
|---|---|
| `health` | 健康检查 |
| `auth` | login/status/whoami/logout，login 支持通过 `--password-stdin` 从标准输入读取密码 |
| `lib` | 资料库列表 |
| `fs` | mkdir/read/write/rename/configure/mv/rm/ls/search/browse/archive/recycle/path resolve。read 按资料库路径或节点 ID 输出 UTF-8 原文，write 支持版本条件和 dry-run，browse 提供只读元数据分页。 |
| `browser-map` | ls/resolve/create/update/rm |
| `browser-bookmark` | tree/match/import/create/update/move/rm |
| `config` | show |
| `upload` | file（直传 MinIO，复用前端同一套 7 端点与 complete reconciliation） |
| `storage` | migrate（入队迁移，含 `--dry-run`）、distribution（按 provider 统计独立对象，按 bucket 统计逻辑文件）、migration ls / status / cancel（迁移任务管理） |
| `resource-monitor` | overview（单库各桶用量、可见文件和当前可达性）；sample（显式采集资源监测历史样本，含 `--dry-run`） |

完整命令示例见 `docs/architecture/cli-minimal-quickstart.md`。

## 4. 保留规则

- CLI 是正式入口，不是临时脚本。
- 命令采用 `of <domain> <action>` 风格。
- flag 使用 kebab-case。
- 禁止隐式位置参数。
- 写命令默认支持 `--dry-run`。
- 支持机器消费的命令必须支持 `--json`。
- CLI 不得私自改写后端 `code/message/data/request_id` 语义。
- `id/path` 双模式必须互斥、必填、错误清晰。

## 5. 下一步任务

按当前优先级：

`fs mv` 支持按源库和目标库的路径或 ID 原子迁移，并返回完整子树回执。见[跨仓库移动](../architecture/node-cross-library-move.md)。

1. `fs cp` 已支持同库和跨库独立复制、源节点与目标目录的 ID 或显示路径、显式递归、冲突策略和 dry-run。后续评估 `fs put`。见[复制契约](../architecture/node-copy-contract.md)。

   `fs cp --async|--operation-id` 与 `fs copy-tasks` 支持进度、回执查询和同一操作重放。
2. 与后端协作补回收站路径解析能力后，再评估 `recycle --path`。
3. 设计 `of version` 与发布安装流程。
4. RAG 命令域开始前，先补对应后端能力和文档契约。

## 6. 质量门禁

每次 CLI 迭代至少验证：

```bash
go test ./...
go build -o ./bin/of ./cmd/cli
./bin/of --help
```

新增命令还必须覆盖：

- 至少 1 条成功路径。
- 至少 1 条参数失败路径。
- `client_test.go` 中关键 path、query、header、body 契约。
- 相关 README、quickstart、进度台账同步更新。

## 7. 维护规则

- 新增或变更命令后，更新本文档的里程碑、命令域覆盖和下一步任务。
- 已完成的批次不再追加流水账，只保留当前结论。
- 若计划优先级变化，先改本文档再开始编码。
