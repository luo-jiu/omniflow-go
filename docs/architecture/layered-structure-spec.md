# 后端分层与数据访问

## 职责

HTTP 按协议绑定、校验和映射错误。CLI 只调 HTTP，不绕过 API 直连用例或数据库。usecase 持有业务流程、权限、事务、审计和预演判断。domain 表达业务对象、值、错误和端口。repository 封装 PostgreSQL、Redis、对象存储及相关客户端。

[导入检查](../../tools/architecture_test.go)覆盖生产代码的直接依赖与 PostgreSQL、Redis 仓储方法的 context。现有 usecase 仍消费 repository 根包。迁移与上传的输入类型归 domain。检查通过不能证明 handler 中没有业务逻辑。

[存储重载](../../internal/storage/registry.go)复用最近装配成功的工厂。公网地址变化时要重建签名客户端。重载失败保留上一次可用实例，成功切换后清理被替换和移除的实例。并发与失败场景见[注册表测试](../../internal/storage/registry_test.go)。

例如[登录用例](../../internal/usecase/auth.go)经用户仓储查询后核验凭据，会话存储接口隔离 Redis key、TTL 和序列化。实际权限与审计依赖见[装配](../../internal/bootstrap/wire_gen.go)。

## 事务、SQL 与生成

- 普通仓储复用调用方 context 和[事务上下文](../../internal/repository/postgres/impl/txctx/)。普通 CRUD 优先生成的 GORM query。递归、复杂聚合等确需 SQL 时集中管理并参数化，避免拼接用户条件。
- 改表先在获准的目标环境执行迁移，核对库与 schema 后再运行 [tools/gen_postgres.sh](../../tools/gen_postgres.sh)。它运行[生成器](../../internal/repository/postgres/gen/main.go)，不执行迁移。默认表集合以生成器为准。
- 检查 [model](../../internal/repository/postgres/model/) 与 [query](../../internal/repository/postgres/query/) 的差异后再写业务代码。不要手改生成物。[离线测试](../../internal/repository/postgres/gen/main_test.go)对照声明、文件和字段，无法核验真实数据库版本。
- 按职责和变更频率拆包。复用若造成额外查询或掩盖事务边界，优先抽取清晰的批量接口。
