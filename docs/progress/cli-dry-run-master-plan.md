# 写操作预演契约

先用 `./bin/of help <域> <命令>` 确认命令是否声明 `--dry-run`。**`of upload file` 与 `of auth login` 没有预演，不能用真实上传或登录验证预演。** `auth logout` 支持预演，预演不清除本地会话，此命令没有 `--json`。

`of fs create-file --dry-run` 使用 `POST /api/v1/nodes/empty-file?dryRun=true`，执行时不带查询串。两次请求使用相同的账号、权限、操作号和目标参数。预演返回 `X-Omniflow-Dry-Run: true`，响应数据包含 `dryRun=true` 和 `result`。CLI 核对标记后输出 `state=validated`、`replayed=false`，不含节点。预演不上传对象、不提交节点或回执，失败时不转为执行或查回。`of fs create-id` 仅在本地生成操作号，`of fs create-status` 以相同请求体调用 `POST /api/v1/nodes/empty-file/status` 只读核对。两者均不接收 `--dry-run`。参见[命令示例](../architecture/cli-minimal-quickstart.md#新建空文件与查回)及[回执测试](../../internal/transport/cli/command_fs_create_file_test.go)。

## 三种需要分别核对的行为

1. **CLI 到 HTTP**　支持预演的远端写命令透传 `dryRun=true`，保持权限、目标、版本和输入一致。真实执行才允许提交。[传输对照测试](../../internal/transport/cli/dry_run_contract_test.go)在假服务比较两次请求并拒绝写入，不能证明生产服务已回滚。
2. **服务端提交**　[事务测试](../../internal/usecase/mutation_contract_test.go)覆盖共用封装的提交、预演回滚、业务错误和缺少事务，具体操作仍需验证共用校验与计划。预演不提交数据库变更，不上传、删除、写缓存或派发异步任务，响应、日志和审计需区分模式。元数据预演校验关系后回滚，不预热封面。复制可以探测源对象，不能写入或清理存储，见[复制测试](../../internal/usecase/node_copy_test.go)。
3. **本地副作用**　`storage recover-image` 与 `storage recover-file` 预演的是本机文件导出，读取操作与目标文件落盘要分别验证，不给只读请求添加写入语义。

## 交付证据

[命令契约测试](../../internal/transport/cli/command_contract_test.go)检查帮助、真实参数与预演用例之间的对应关系。新写操作还需单独验证冲突、无变更、权限拒绝及提交结果不明确的恢复。预演结果不是稍后执行必然成功的保证。未在隔离环境核实的数据库、对象存储和审计行为应明确标记。
