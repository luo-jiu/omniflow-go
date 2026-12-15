# OmniFlow Go

OmniFlow 的 HTTP 服务和 `of` 命令行客户端。两者通过同一 HTTP 契约访问资料库。生产装配见 [应用初始化](internal/bootstrap/wire_gen.go)，包含资料库权限、访问锁和审计。

## 本地验证

在项目根目录执行 `./tools/check.sh`。它依次检查格式、装配一致性、静态分析结果和测试，构建 `bin/of` 并验证帮助。常规检查使用本地假服务，跳过需要显式开关的真实数据源测试。可通过 `./bin/of help` 浏览当前命令。

## 服务与配置

本地启动前请确认配置指向预期环境。

```bash
GOCACHE=/tmp/go-build go run ./cmd/server -config ./configs/config.yaml
```

健康检查入口为 `GET /healthz` 与 `GET /api/v1/health`。查看[配置与日志](docs/logging.md)和[容器部署](docs/architecture/docker-image-deployment.md)。调整 [Wire 依赖](internal/bootstrap/wire.go)或[装配适配器](internal/bootstrap/providers.go)时，运行 `GOCACHE=/tmp/go-build go run -mod=readonly github.com/google/wire/cmd/wire gen ./internal/bootstrap`。常规检查只比较生成差异。

## 维护入口

[业务契约](docs/architecture/go-backend-handoff.md) · [实际路由](docs/progress/go-api-contract-status.md) · [CLI 用法](docs/architecture/cli-minimal-quickstart.md) · [命令开发](cmd/cli/README.md) · [开发约定](AGENTS.md)
