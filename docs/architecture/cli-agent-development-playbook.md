# CLI 开发定位

先从 [命令树](../../internal/transport/cli/app.go) 找具体处理器。对照 [HTTP 路由](../../internal/transport/http/router/) 和请求测试确认所需权限、成功与失败语义。用法见 [CLI 约定](../../cmd/cli/README.md)，完整命令和选项可以[离线列出](../progress/cli-development-plan-status.md)。

- 支持 ID 与路径时，同一目标二选一并拒绝歧义。回收站条目已删除，不能用存活目录的 children 解析恢复或彻删目标。
- 已知完整路径可直接使用，旧 ID 对应的版本仍需核对。命令返回前发生超时，先按业务回执核对，不能将同名节点当作成功证据。
- 新增预演选项时给[传输测试](../../internal/transport/cli/dry_run_contract_test.go)补最小输入，在 usecase 单独覆盖权限、回滚和外部存储。导出本机文件需验证预演不落盘。
- 修改后使用刚构建的 `./bin/of` 核对双语帮助与示例，避免 PATH 中的旧版本误导。[示例测试](../../internal/transport/cli/doc_examples_test.go)离线解析文档中的命令路径和选项名。必填值、业务含义与可脚本化输出另测。
