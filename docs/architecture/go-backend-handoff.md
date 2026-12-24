# 后端业务索引

按本次问题选择一项，模块间共享的职责见[分层规范](layered-structure-spec.md)及[目录速览](internal-structure-overview.md)。

| 关注点 | 依据 |
| --- | --- |
| 路由、状态码和兼容例外 | [当前路由](../progress/go-api-contract-status.md)、[错误标识与翻译](internationalization.md) |
| 权限与会话 | [资料库访问锁](library-access-lock.md)、[生产装配](../../internal/bootstrap/wire_gen.go)、[审计和日志](../logging.md) |
| 节点、目录版本和标签 | [节点元数据](node-metadata-contract.md)、[查询](node-metadata-query.md)、[标签](library-tags.md)、[增量更新](node-tag-delta.md) |
| 并发与恢复 | [条件写入](conditional-file-write.md)、[改名](node-conditional-rename.md)、[复制](node-copy-contract.md)、[跨库移动](node-cross-library-move.md) |
| 存储 | [直传](upload-direct-design.md)、[迁移](storage-migration-design.md)、[监测](resource-monitor-console.md)、[缩略图](gallery-thumbnail-contract.md) |
| CLI 和集成 | [命令开发](cli-agent-development-playbook.md)、[预演](../progress/cli-dry-run-master-plan.md)、[示例资料](test-library-fixtures.md) |

## 编辑已有存储连接

[`PUT /api/v1/storage/providers/:alias`](../../internal/transport/http/handler/storage_config.go) 按去掉首尾空白的别名精确查找。请求字符串按原规则去掉首尾空白后，`type`、`endpoint`、`publicEndpoint`、`useSSL`、`bucket`、`region` 须与运行中该别名的原始配置逐字段相等。只改 `label` 不改变目标。任一连接字段不同，沿用请求值，不带入原凭据。省略可选连接字段仍按空串或 false 处理。

同一目标的 `accessKey`、`secretKey` 分别处理，非空时替换，省略、null、空串或纯空白时保留原值。列表只返回脱敏结果，客户端不可把掩码当作输入。旧版会用空值覆盖，当前协议无法另行表达同一目标的显式清空，旧客户端不能再靠留空切为匿名。新增和原本双空的连接仍可匿名。MinIO 任一项为空时采用匿名访问，补齐缺项后可转为签名访问。

仍先保存再重载。重载失败时，磁盘可能已更新，运行实例仍用旧配置。再次编辑前需先核实两者是否一致。见[更新与失败回归](../../internal/transport/http/handler/storage_config_test.go)。

## 工作区读取根节点

`GET /api/v1/nodes/library/:libraryId/root` 通过内容访问权限检查后，选择本库 ID 最小的存活根目录，缺根时创建。PostgreSQL 在库内检查父引用，健康库只返回校验结果。发现异常时用一条更新语句重新检查并将异常节点挂回根目录。父节点缺失、属于另一库、是文件或指向节点自身都需要修复。存活节点需要存活父目录，回收站里的子项可以保留同库回收站父目录。普通目录之间的多节点环沿用原有处理范围。

使用一次性 PostgreSQL 数据库 `omniflow_root_test`，将连接地址放入 `OMNIFLOW_ROOT_TEST_DSN`。测试在事务内建立连接私有的临时表，覆盖缺根创建、软删除、跨库引用、重复调用和写失败后的重试。基准含 50,000 个合成节点，只计时仓储读取根节点的过程。在 macOS arm64 的隔离 PostgreSQL 17.11 上，每组执行十次，取五组中位数。健康库每次调用耗时从 60.67 ms 降至 17.66 ms，Go 分配字节数从 92,072,216 降至 26,838。桌面从双击到目录可操作的耗时另见前端验证矩阵。

```bash
GOCACHE=/tmp/go-build go test -run 'Test(CheckParentReferences|EnsureLibraryRootWithPostgres)' ./internal/repository/postgres/impl/node
GOCACHE=/tmp/go-build go test -run '^$' -bench '^BenchmarkHealthyLibraryRoot$' -benchtime=10x -count=5 -benchmem ./internal/repository/postgres/impl/node
```
