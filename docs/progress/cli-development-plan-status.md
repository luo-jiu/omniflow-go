# CLI 命令与交付状态

当前命令由[命令树](../../internal/transport/cli/app.go)提供。在 Go 项目根运行以下命令，无需登录即可列出实际命令路径与解析选项。

```bash
GOCACHE=/tmp/go-build go test -count=1 -v -run '^TestCLICommandContracts$' ./internal/transport/cli
```

- [CLI 用法](../architecture/cli-minimal-quickstart.md)提供示例。受保护资料库的前台授权、只读查询与写入权限有别。
- 对照[预演](cli-dry-run-master-plan.md)、[批量改名回执](../architecture/node-conditional-rename.md)、[复制恢复](../architecture/node-copy-contract.md)、[文件标签](../architecture/library-tags.md)和[存储迁移](../architecture/storage-migration-design.md)确认命令能够提供的结果。
- 回收站路径解析、跨平台独立分发和知识库检索是后续评估方向。早期 `xfer`、`watch`、`file edit` 命令提案不作为当前能力或排期。实际上传入口与文本保存分别查 `of help upload file` 和 `of help fs write`。
