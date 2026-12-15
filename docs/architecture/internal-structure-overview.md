# Internal 目录速览

[分层检查](layered-structure-spec.md) · [运行时装配](../../internal/bootstrap/wire_gen.go)

| 目录 | 职责 |
|---|---|
| `actor/` | 执行者模型，描述用户、系统、Agent、集成身份等调用主体 |
| `app/` | 应用级装配入口或顶层运行对象 |
| `audit/` | 审计能力，记录关键写链路和安全相关行为 |
| `authz/` | 授权模型与权限判断 |
| `bootstrap/` | 启动装配，包含配置加载、数据库、Redis、日志、wire 注入 |
| `config/` | 配置结构、默认值、校验和解析 |
| `domain/` | 领域对象、值对象、领域错误、端口接口 |
| `repository/` | 数据库、缓存、对象存储等端口实现 |
| `server/` | HTTP server 启动与宿主层封装 |
| `storage/` | 对象存储等外部存储能力抽象或辅助 |
| [thumbnail/](../../internal/thumbnail/) | 缩略图解码、变换和输出 |
| `transport/` | HTTP、CLI 适配层，MCP 目录预留 |
| `usecase/` | 业务动作与查询入口，承载事务、权限、审计、`dry-run` 编排 |
