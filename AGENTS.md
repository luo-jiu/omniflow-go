# OmniFlow Go 服务与 CLI

沿实际调用链小步修改。代码入口见 [README](README.md)。先查本次涉及的[业务契约](docs/architecture/go-backend-handoff.md)，只读相关章节。

## 修改时

- 保持 HTTP 方法、路径、字段大小写、响应外壳、错误语义和 CLI 机器输出兼容。涉及协议时核对调用方、成功及失败路径。人读提示在同一改动中交付所有支持语言，新增语言覆盖存量，见[国际化](docs/architecture/internationalization.md)。
- HTTP 层负责绑定与响应，CLI 只调用 HTTP。权限、事务、审计和副作用归 usecase，存储细节归 repository。端口与依赖边界见[分层规范](docs/architecture/layered-structure-spec.md)。业务和导出声明用简洁中文注释。
- 新写操作共用真实校验和预演路径。预演禁止提交数据库变更、上传、删除、缓存写入和派发任务。日志及审计区分模式，测试覆盖拒绝和外部副作用。先查[支持范围](docs/progress/cli-dry-run-master-plan.md)，尤其不能把上传当预演。
- 新增或调整可操作能力时同步核对 [CLI](cmd/cli/README.md) 的命令、帮助、参数、机器输出、HTTP 请求和结果核对。缺项补实现与测试。
- 改表先执行对应迁移，再运行 `tools/gen_postgres.sh` 生成 model/query。不要手改生成物。优先 GORM/gen，必要的递归、复杂聚合等用参数化 SQL。仓储沿用调用方 context 和事务。
- 禁止在首个资料库做任何开发验证。不默认连接真实数据库、Redis 或对象存储。联调优先本机 dbgate，真实写操作需明确许可。日志、示例和快照脱敏。

## 验证与交付

- Go 命令默认 `GOCACHE=/tmp/go-build`。代码变更先对改动文件执行 `gofmt`，再运行 [tools/check.sh](tools/check.sh)。新能力至少覆盖成功和失败，优先 fake、httptest 和临时目录。
- 接口、权限、存储、事务或操作语义变化时，按[文档约定](docs/architecture/documentation-standard.md)同步更新契约并说明兼容影响。
