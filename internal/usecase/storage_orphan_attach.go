package usecase

import (
	"context"
	"errors"
	"fmt"
	"time"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	domainnode "omniflow-go/internal/domain/node"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/storage"
)

// AttachStorageOrphansTimeout 限制一次目录挂载事务持锁的时间。
const AttachStorageOrphansTimeout = 2 * time.Minute

// AttachStorageOrphansCommand 在指定资料库根目录下创建未引用对象的核对目录。
type AttachStorageOrphansCommand struct {
	Actor      actor.Actor
	LibraryID  uint64
	FolderName string
	DryRun     bool
}

// AttachStorageOrphansResult 只暴露汇总；目录 ID 只在实际创建后返回。
type AttachStorageOrphansResult struct {
	FolderID uint64 `json:"folderId,omitempty"`
	Attached int64  `json:"attached"`
	Bytes    int64  `json:"bytes"`
	Skipped  int64  `json:"skipped"`
	DryRun   bool   `json:"dryRun"`
}

// AttachStorageOrphans 为已有存储记录建立文件节点，整批作为一个数据库事务提交。
func (u *DirectoryUseCase) AttachStorageOrphans(ctx context.Context, cmd AttachStorageOrphansCommand) (*AttachStorageOrphansResult, error) {
	if cmd.LibraryID == 0 {
		return nil, fmt.Errorf("%w: library id is required", ErrInvalidArgument)
	}
	if _, _, err := copyNodeName(cmd.FolderName, domainnode.TypeDirectory); err != nil {
		return nil, err
	}
	version, err := u.authorizeOrphanOwner(ctx, cmd.Actor, cmd.LibraryID, true)
	if err != nil {
		return nil, err
	}
	if u.nodes == nil || u.nodes.nodes == nil || u.nodes.tx == nil || u.registry == nil {
		return nil, ErrRecoveryUnavailable
	}
	buckets := orphanMountBuckets(u.registry)
	if len(buckets) == 0 {
		return nil, ErrRecoveryUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, AttachStorageOrphansTimeout)
	defer cancel()
	result := &AttachStorageOrphansResult{DryRun: cmd.DryRun}
	err = u.nodes.withinMutationTx(ctx, cmd.DryRun, func(tx context.Context) error {
		// 与跨库移动及访问策略修改互斥。提交前再次检查可被单独撤销的会话授权。
		if err := u.nodes.nodes.LockLibrariesForMove(tx, cmd.LibraryID, cmd.LibraryID); err != nil {
			return err
		}
		id, count, size, skipped, err := u.nodes.nodes.MountStorageOrphans(tx, cmd.LibraryID, cmd.FolderName, buckets)
		if err != nil {
			return err
		}
		current, err := u.authorizeOrphanOwner(tx, cmd.Actor, cmd.LibraryID, true)
		if err != nil {
			return err
		}
		if current != version {
			return authz.ErrLibraryLocked
		}
		result.Attached, result.Bytes, result.Skipped = count, size, skipped
		if !cmd.DryRun {
			result.FolderID = id
		}
		return nil
	})
	_ = u.writeAudit(ctx, cmd.Actor, "storage.orphans.attach", err == nil, map[string]any{
		"library_id": cmd.LibraryID, "dry_run": cmd.DryRun, "mode": resolveMutationMode(cmd.DryRun),
	})
	switch {
	case errors.Is(err, repository.ErrNotFound):
		return nil, ErrNotFound
	case errors.Is(err, repository.ErrConflict):
		return nil, ErrNodeNameConflict
	case err != nil:
		return nil, err
	default:
		return result, nil
	}
}

// 只读取本进程的配置；旧记录使用类型名时沿用普通节点的 provider 解析规则。
func orphanMountBuckets(registry *storage.StorageRegistry) map[string]string {
	buckets := make(map[string]string)
	for _, alias := range registry.Aliases() {
		config, _, ok := registry.ProviderConfigByAlias(alias)
		if !ok {
			continue
		}
		buckets[alias] = config.Bucket
		if legacy, _, ok := registry.ProviderConfigByAlias(config.Type); ok {
			buckets[config.Type] = legacy.Bucket
		}
	}
	return buckets
}
