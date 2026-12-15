# 后端国际化规范

更新时间：2026-12-02

适用范围：Go HTTP API、CLI、持久化数据及桌面端和插件共同消费的契约。首期语言为简体中文 `zh-CN` 和英文 `en-US`。客户端运行时、资源格式和跨仓库实施顺序分别见 [OmniFlow 国际化主规范](../../../omniflow-app/docs/internationalization.md) 和 [国际化派工与验收](../../../omniflow-app/docs/internationalization-rollout.md)。

## 功能与翻译同步交付

- 新增功能或修改现有行为时，涉及的 CLI 帮助、参数校验、进度、成功及失败提示必须随功能一起提交。复用已有语义键，新增键或修改文案含义时同步更新 `internal/transport/cli/locales/` 中所有已支持语言的模板，并保持命名参数一致。
- 新增需要调用方展示的业务原因时，服务端交付稳定标识、必要参数和兼容测试。使用该原因的 CLI 或桌面入口在同一功能变更中配齐各语言提示。用户原文、文件内容、机器输出和诊断遵循下文的契约。
- 引入新语言时，补齐全部现有 CLI 消息，登记语言目录、终端语言匹配规则，并将该语言纳入目录键与参数一致性测试。提交前用该语言运行受影响的命令，核对帮助或提示，以及相应的 JSON、原文和退出码。运行时的语言回退仅用于兼容。[目录测试](../../internal/transport/cli/i18n_test.go)检查语言注册、重复键、空译文及模板语法树中的参数，包含条件分支里的字段。

## 1. 哪些内容需要翻译

| 场景 | 负责方与规则 |
| --- | --- |
| 桌面按钮、任务状态、错误提示、插件宿主的系统提示 | 各展示端根据业务标识和参数生成文案。接口提供数据，Go 服务无需根据 `Accept-Language` 翻译现有响应。 |
| `of help`、面向人的提示、表头、成功摘要 | CLI 使用自己的消息目录，在最终输出时翻译。命令、flag 和可执行示例里的参数值保持可复制。 |
| 用户创建的仓库名、目录、文件名、标签、书签标题、文件正文 | 逐字保留。预设的 `presetKey=red` 的存量名称也可能为「我的红色」。有持久化名称的标签按原名展示，创建表单内系统提供的默认选项可按语言显示。[标签回归用例](../../internal/usecase/library_tag_test.go) |
| 审计事件、日志字段、第三方错误、任务历史、接口与 CLI 的机器输出 | 保留原始语义、精度及诊断。只在查看界面翻译状态名或外围说明。任务已有的 `errorMessage` 是历史诊断，切换语言时不改写、不从文字反推业务分支。[后台复制](../../internal/domain/node/copy_task.go) · [存储迁移](storage-migration-design.md) |
| 插件、脚本与 Agent 交互 | 保留操作名称、能力 ID、枚举、审批与回执字段。批量改名的 `state=committed`、`validated`、`not_found` 有不同结果语义，宿主按结果显示文案，提案中的目标文件名逐字保留。[条件批量改名](node-conditional-rename.md) |

桌面当前读取账号 `user.ext.omniflowPreferencesV1.language` 的显式选择，`app-language` 是设备缓存。新增翻译无需给业务表加列，也无需双写通用偏好接口。若后续迁移到 `user_preferences`，要明确读取顺序及唯一写入入口，并遵守 namespace 完整替换与 `expectedRevision` 冲突处理。CLI 在登录前也需要帮助和错误提示，独立选择终端语言。[用户偏好契约](user-preferences.md)

## 2. API 错误与新旧客户端

现有 HTTP 公共响应为 `code/message/data/request_id`。成功 `code="0"`、`message="success"`，无数据返回 `data:null`。锁定等错误已有专用码，多个参数、冲突、找不到和过期错误则共用 `A000001`。例如节点重名已有公开约定：HTTP 409，`message` 必须精确为「同一目录下已存在同名节点」。错误翻译不得破坏这一断言。还需要检查鉴权中间件等直接写响应的入口。[统一响应](../../internal/transport/http/handler/result.go) · [鉴权中间件](../../internal/transport/http/middleware/auth.go) · [API 契约](../progress/go-api-contract-status.md) · [重名测试](../../internal/usecase/node_name_conflict_test.go)

消费规则及后续兼容扩展：

1. 优先利用已有的明确业务码。例如 HTTP 423 + `LIBRARY_LOCKED` 可直接映射仓库解锁提示。对 409 + `A000001` 一律显示“重名”会误导用户，同一组合也可能表示版本已过期。
2. 业务确实需要区分共用码时，在原错误响应的**顶层**增量提供可选 `reason`，值为稳定的 `UPPER_SNAKE_CASE`。例如重名可约定 `NODE_NAME_CONFLICT`。如译文需要动态量，再提供可选的 `params` 对象。逐项约定参数名、类型、单位和公开范围，无参数即省略。首批响应提供可选的 `reason`，当前没有需要公开的参数。将来新增原因或参数时同步接口契约、调用端和回归用例。
3. 在产生错误的业务分支保留可识别的 Go 错误，维持既有 `errors.Is`、`errors.As`、`Error()` 和包装语义。handler 据此附加原因，保持原 HTTP 状态和四个原字段，包括业务允许展示的原始错误全文。不要把显示语言放入 usecase、repository 或服务进程全局变量，也不要新建国际化专用路由。原有 `dryRun` 包装及身份/权限隔离照旧。[错误包装实现](../../internal/usecase/persistence.go)
4. 客户端按**已知 reason → 有明确语义的 code → 当前操作的通用失败提示**降级，保留原始诊断及 `request_id` 供排查，沿用现有脱敏和可见性约束。已经公开的旧版本文本匹配若承担业务分支，集中到兼容适配层并保留精确输入回归。新增逻辑按标识判断。客户端应能接受缺少或未知 `reason`、缺少必要参数，回到已知安全提示。

例如旧客户端在同一重名响应上仍读到原来的 `message`。新客户端读取可选 `reason` 后，可以从客户端消息目录取出英文句子 “An item with this name already exists in this folder.”若参数含真实文件名，按文本插值，保留用户输入。数据库、对象存储的底层原始错误不应被整段复制到新增的 `params`。

首批响应兼容矩阵

| 场景 | HTTP 和业务码 | 可选原因 | 兼容要求 |
| --- | --- | --- | --- |
| 同目录重名 | HTTP 409，`A000001` | `NODE_NAME_CONFLICT` | 创建、重命名、移动、恢复及通过节点创建链路完成的直传仍返回「同一目录下已存在同名节点」 |
| 条件版本变更或通用冲突 | HTTP 409，`A000001` | 省略 | 原诊断区分原因，展示层使用操作对应的通用提示 |
| 资料库锁定 | HTTP 423，`LIBRARY_LOCKED` | 省略 | 专用业务码可直接决定解锁提示 |
| 鉴权失败 | HTTP 401，`A00200` | 省略 | 中间件响应继续包含原诊断、`data:null` 和请求 ID |

旧客户端忽略可选字段，新客户端可以通过适配层识别旧服务端精确的重名文案。未来原因或不可解析的可选字段在客户端按兼容路径处理，诊断保留原值。

## 3. CLI 语言与输出边界

目前 `of` 的命令树和帮助主要在 `app.go` 组装，`printJSON`、`failErr` 分别写 stdout 和 stderr。API 客户端的 `APIError` 保存 status、code、message、request ID。每个命令的 `--json` 有各自公开的成功输出，失败以退出码 1 和 stderr 的 `error: <message>` 报告。[命令树](../../internal/transport/cli/app.go) · [输出函数](../../internal/transport/cli/helpers.go) · [API 客户端](../../internal/transport/cli/client.go) · [CLI 约定](../../cmd/cli/README.md)

CLI 实施时按以下约定：

- 每次创建 CLI App 时解析一次语言。约定优先级为首个非空的 `OMNIFLOW_LANG`、`LC_ALL`、`LC_MESSAGES`、`LANG`。前者是 CLI 的覆盖入口。终端值先去掉编码及修饰符、转换区域分隔，再匹配受支持的语言。`en`、`en_GB.UTF-8` 等英文输入均选用 `en-US` 目录，中文变体用 `zh-CN`，`C`/`POSIX` 用 `en-US`，未设置或不支持的语言回到 `zh-CN`。缺少英文消息时回退到同 key 的中文，并使消息目录完整性检查失败。[Go 语言标签与匹配](https://pkg.go.dev/golang.org/x/text/language)
- 人读文案使用稳定的语义 key、整句模板及命名参数。CLI 消息目录随 `of` 打包，使离线终端也能显示本地帮助。不同语言共享参数和含义，不在命令实现中拼译文片段。可翻译列标题和计数说明，实际日期、大小、数量只在人读展示阶段格式化。
- 人读 API 错误按原因或业务码显示当前语言，保留命令阶段、操作 ID，以及响应的 HTTP 状态、业务码和请求 ID。遇到未知原因时显示当前语言的通用失败提示，并原样附上服务端诊断。
- 保留命令路径、flag、机器可解析值、stdout/stderr 分工和 0/1 退出码。`--json` 模式的字段、类型、枚举、时间格式、数值、`null`、换行与诊断约定继续适用。失败时保留原始 API message 和 code，不给 JSON 补一层显示用 envelope，不在 stdout 打印翻译或进度。
- 有些普通 stdout 本身也是数据通道。比如 `of fs read` 的输出是文件原始文本，包含行尾与空白，切换语言不得加标题或调整换行。其他已承诺给脚本的输出遵守各命令契约。[文本读取用例](../../internal/transport/cli/command_fs_read_test.go)

## 4. 派工与验收

| 包 | 交付与验收 |
| --- | --- |
| API 兼容 | 盘点客户端确实依赖的错误。为每项列出入口、当前 status/code/message、业务判断、拟增 reason 及安全参数。先验证旧客户端读取扩展响应、再验证新客户端读取旧响应。覆盖一个明确 code、同码的两种业务冲突、未知 reason、无参数场景和鉴权失败，核对 `data:null`、原始诊断和请求 ID。 |
| CLI 人读层 | 一个负责语言解析、目录及回归的所有者维护共享文件。其余按命令域迁移。双语比较成功命令的 JSON、失败的 stderr 和退出码。再检查 help 的正文和可复制示例、带空白的 `fs read`、缺翻译回退以及不同语言变量的优先级。以受控时钟/固定响应避免把数据波动误认为语言差异。 |
| 原始数据与插件契约 | 在两种语言下读取同一份带历史自定义名称的预设标签、用户命名文件、任务错误和插件调用回执。逐字段比对 ID、原名、状态、时间和数值。切换语言不产生库节点、标签或历史任务写入。 |

实现阶段以 `GOCACHE=/tmp/go-build go test ./internal/transport/http/... ./internal/transport/cli/... ./internal/usecase/...` 作定向验证，再按仓库要求运行全量检查。接口扩展发布时记录首批 reason 和参数清单到对应业务契约。CLI 语言解析、参数或帮助变化同步 [CLI 文档](../../cmd/cli/README.md) 及 [CLI 开发手册](cli-agent-development-playbook.md)。

首批回归以受控服务端与 SQL mock 验证重名端点的真实绑定、业务错误、dry-run 回滚及旧响应字段，并覆盖锁定、同码的非重名冲突和鉴权。CLI 测试通过两种语言读取含中文、CRLF 和行尾空白的原文，比较创建目录 dry-run JSON 和失败诊断的字节。真实桌面的解锁挑战和上传验收由相应产品批次记录。
