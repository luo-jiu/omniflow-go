package usecase

import (
	"context"
	"fmt"
	"log/slog"
	"path"
	"strings"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	domain "omniflow-go/internal/domain/migration"
	migrationpg "omniflow-go/internal/repository/postgres/impl/migration"

	"github.com/google/uuid"
	"github.com/samber/lo"
)

// EnqueueMigrationBatchCommand 按选择的起点顺序将唯一物理对象迁移到目标存储。
type EnqueueMigrationBatchCommand struct {
	Actor          actor.Actor
	LibraryID      int64
	RootNodeIDs    []int64
	TargetProvider string
	DryRun         bool
}

// EnqueueMigrationBatchResult 包含整批去重后的规模与本次已入队的普通迁移任务。
type EnqueueMigrationBatchResult struct {
	Tasks          []domain.Task
	PlannedObjects int64
	PlannedBytes   int64
}

type migrationRootPlan struct {
	rootExists bool
	task       migrationpg.CreateTaskInput
	items      []migrationpg.CreateItemInput
}

func (u *MigrationUseCase) planMigration(ctx context.Context, cmd EnqueueMigrationBatchCommand) ([]migrationRootPlan, string, error) {
	if u.repo == nil || u.registry == nil || u.tx == nil {
		return nil, "", fmt.Errorf("%w: migration not configured", ErrInvalidArgument)
	}
	if cmd.LibraryID <= 0 || len(cmd.RootNodeIDs) == 0 {
		return nil, "", fmt.Errorf("%w: libraryId and rootNodeIds are required", ErrInvalidArgument)
	}
	rootIDs := lo.Uniq(cmd.RootNodeIDs)
	for _, id := range rootIDs {
		if id <= 0 {
			return nil, "", fmt.Errorf("%w: invalid root node id", ErrInvalidArgument)
		}
	}
	target := strings.TrimSpace(cmd.TargetProvider)
	if target == "" {
		return nil, "", fmt.Errorf("%w: targetProvider is required", ErrInvalidArgument)
	}
	if err := u.authorize(ctx, cmd.Actor, uint64(cmd.LibraryID), authz.ActionWrite); err != nil {
		return nil, "", err
	}
	store, err := u.registry.Get(target)
	if err != nil {
		return nil, "", fmt.Errorf("%w: storage provider %q: %v", ErrInvalidArgument, target, err)
	}
	if _, alias, ok := u.registry.ProviderConfigByAlias(target); ok {
		target = alias
	}
	objects, err := u.repo.EnumerateMigrationRoots(ctx, cmd.LibraryID, rootIDs, target)
	if err != nil {
		return nil, "", fmt.Errorf("enumerate storage objects: %w", err)
	}
	plans := make([]migrationRootPlan, 0, len(rootIDs))
	for _, id := range rootIDs {
		refs, exists := objects[id]
		plan := migrationRootPlan{
			rootExists: exists,
			task: migrationpg.CreateTaskInput{ActorID: cmd.Actor.ID, LibraryID: cmd.LibraryID, RootNodeID: id,
				TargetProvider: target, TotalObjects: int32(len(refs))},
			items: make([]migrationpg.CreateItemInput, 0, len(refs)),
		}
		for _, ref := range refs {
			plan.task.TotalBytes += ref.ContentLength
			plan.items = append(plan.items, migrationpg.CreateItemInput{
				StorageObjectID: ref.StorageObjectID, SourceProvider: ref.Provider, SourceBucket: ref.Bucket,
				SourceKey: ref.ObjectKey, FileSize: ref.ContentLength,
				TargetKey: fmt.Sprintf("libraries/%d/%s%s", cmd.LibraryID, uuid.NewString(), path.Ext(ref.ObjectKey)),
			})
		}
		plans = append(plans, plan)
	}
	return plans, store.Bucket(), nil
}

func (u *MigrationUseCase) createMigrationTasks(ctx context.Context, principal actor.Actor, plans []migrationRootPlan) ([]domain.Task, error) {
	tasks := make([]domain.Task, 0, len(plans))
	err := u.tx.WithinTx(ctx, func(txCtx context.Context) error {
		for _, plan := range plans {
			if len(plan.items) == 0 {
				continue
			}
			plan.task.ID = uuid.NewString()
			task, err := u.repo.CreateTaskWithItems(txCtx, plan.task, plan.items)
			if err != nil {
				return err
			}
			tasks = append(tasks, task)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("create migration task: %w", err)
	}
	for _, task := range tasks {
		_ = u.writeAudit(ctx, principal, "migration.enqueue", true, map[string]any{
			"mode": "execute", "task_id": task.ID, "library_id": task.LibraryID, "root_node_id": task.RootNodeID,
			"target_provider": task.TargetProvider, "total_objects": task.TotalObjects, "total_bytes": task.TotalBytes,
		})
		slog.InfoContext(ctx, "migration.enqueue", "task_id", task.ID, "library_id", task.LibraryID,
			"target_provider", task.TargetProvider, "total_objects", task.TotalObjects, "total_bytes", task.TotalBytes)
	}
	return tasks, nil
}

// EnqueueBatch 校验整组选中节点，并在一个事务内创建所有非空任务。
func (u *MigrationUseCase) EnqueueBatch(ctx context.Context, cmd EnqueueMigrationBatchCommand) (EnqueueMigrationBatchResult, error) {
	plans, _, err := u.planMigration(ctx, cmd)
	if err != nil {
		return EnqueueMigrationBatchResult{}, err
	}
	result := EnqueueMigrationBatchResult{Tasks: []domain.Task{}}
	for _, plan := range plans {
		if !plan.rootExists {
			return EnqueueMigrationBatchResult{}, ErrNotFound
		}
		result.PlannedObjects += int64(plan.task.TotalObjects)
		result.PlannedBytes += plan.task.TotalBytes
	}
	if !cmd.DryRun && result.PlannedObjects > 0 {
		result.Tasks, err = u.createMigrationTasks(ctx, cmd.Actor, plans)
		if err != nil {
			return EnqueueMigrationBatchResult{}, err
		}
	}
	_ = u.writeAudit(ctx, cmd.Actor, "migration.enqueue_batch", true, map[string]any{
		"mode": resolveMutationMode(cmd.DryRun), "library_id": cmd.LibraryID, "root_count": len(plans),
		"target_provider": plans[0].task.TargetProvider, "planned_objects": result.PlannedObjects, "planned_bytes": result.PlannedBytes,
	})
	return result, nil
}
