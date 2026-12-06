package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/audit"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/config"
	domainmigration "omniflow-go/internal/domain/migration"
	"omniflow-go/internal/repository"
	migrationpg "omniflow-go/internal/repository/postgres/impl/migration"
	"omniflow-go/internal/storage"
)

// EnqueueMigrationCommand 创建迁移任务的入参。
//
//	DryRun=true 时仅跑校验和枚举，返回未落库的 PreviewTask，不会真正建表行；
//	这是 CLI / Web 在确认前给用户展示的"将迁移 X 文件 / Y 字节"占位结果。
type EnqueueMigrationCommand struct {
	Actor          actor.Actor
	LibraryID      int64
	RootNodeID     int64
	TargetProvider string
	DryRun         bool
}

// EnqueueMigrationResult 是 Enqueue 的返回值。
//
//	真实执行：Task 是已落库的任务；
//	DryRun：Task.ID 为空，TotalObjects/TotalBytes 反映将要迁移的规模。
type EnqueueMigrationResult struct {
	DryRun           bool
	Task             domainmigration.Task
	TargetProvider   string
	TargetBucket     string
	PlannedObjects   int32
	PlannedBytes     int64
	SkippedSameProv  int32
	StorageObjectIDs []int64
}

// MigrationUseCase 编排存储迁移业务流程：枚举 → 建任务 → worker 抢任务 → 切引用 → 删源。
type MigrationUseCase struct {
	repo        *repository.MigrationRepository
	registry    *storage.StorageRegistry
	authorizer  authz.Authorizer
	auditLog    audit.Sink
	tx          repository.Transactor
	cfg         *config.Config
	activeItems sync.Map // 子项 ID → migrationItemRun，仅用于中断本进程的在途 I/O。
}

type migrationItemRun struct {
	taskID string
	cancel context.CancelFunc
}

// NewMigrationUseCase 构造迁移 UC。
func NewMigrationUseCase(
	repo *repository.MigrationRepository,
	registry *storage.StorageRegistry,
	authorizer authz.Authorizer,
	auditLog audit.Sink,
	tx repository.Transactor,
	cfg *config.Config,
) *MigrationUseCase {
	return &MigrationUseCase{
		repo:       repo,
		registry:   registry,
		authorizer: authorizer,
		auditLog:   auditLog,
		tx:         tx,
		cfg:        cfg,
	}
}

// Enqueue 创建迁移任务。
func (u *MigrationUseCase) Enqueue(ctx context.Context, cmd EnqueueMigrationCommand) (EnqueueMigrationResult, error) {
	if cmd.RootNodeID <= 0 || cmd.LibraryID <= 0 {
		return EnqueueMigrationResult{}, fmt.Errorf("%w: libraryId and rootNodeId are required", ErrInvalidArgument)
	}
	selection := EnqueueMigrationBatchCommand{
		Actor: cmd.Actor, LibraryID: cmd.LibraryID, RootNodeIDs: []int64{cmd.RootNodeID},
		TargetProvider: cmd.TargetProvider, DryRun: cmd.DryRun,
	}
	plans, bucket, err := u.planMigration(ctx, selection)
	if err != nil {
		return EnqueueMigrationResult{}, err
	}
	plan := plans[0]
	target := plan.task.TargetProvider
	result := EnqueueMigrationResult{
		DryRun: cmd.DryRun, TargetProvider: target, TargetBucket: bucket,
		PlannedObjects: plan.task.TotalObjects, PlannedBytes: plan.task.TotalBytes,
		StorageObjectIDs: make([]int64, 0, len(plan.items)),
	}
	for _, item := range plan.items {
		result.StorageObjectIDs = append(result.StorageObjectIDs, item.StorageObjectID)
	}
	if cmd.DryRun {
		result.Task = domainmigration.Task{
			ActorID: cmd.Actor.ID, LibraryID: cmd.LibraryID, RootNodeID: cmd.RootNodeID,
			TargetProvider: target, Status: domainmigration.TaskStatusPending,
			TotalObjects: result.PlannedObjects, TotalBytes: result.PlannedBytes,
		}
		_ = u.writeAudit(ctx, cmd.Actor, "migration.enqueue", true, map[string]any{
			"mode": "dry-run", "library_id": cmd.LibraryID, "root_node_id": cmd.RootNodeID,
			"target_provider": target, "planned_objects": result.PlannedObjects, "planned_bytes": result.PlannedBytes,
		})
		return result, nil
	}
	if len(plan.items) == 0 {
		return EnqueueMigrationResult{}, fmt.Errorf("%w: no storage objects to migrate (already on %s or empty)", ErrInvalidArgument, target)
	}
	tasks, err := u.createMigrationTasks(ctx, cmd.Actor, plans)
	if err != nil {
		return EnqueueMigrationResult{}, err
	}
	result.Task = tasks[0]
	return result, nil
}

// Cancel 将任务和未完成子项一起结束。已经切换引用的对象保留其迁移结果。
func (u *MigrationUseCase) Cancel(ctx context.Context, principal actor.Actor, taskID string) error {
	task, err := u.loadTask(ctx, principal, taskID)
	if err != nil {
		return err
	}
	if task.IsTerminal() {
		return fmt.Errorf("%w: task already terminal: %s", ErrConflict, task.Status)
	}

	if err := u.tx.WithinTx(ctx, func(txCtx context.Context) error {
		changed, err := u.repo.FinishTask(txCtx, task.ID, domainmigration.TaskStatusCanceled)
		if err != nil {
			return err
		}
		if !changed {
			return fmt.Errorf("%w: task already terminal", ErrConflict)
		}
		skipped, err := u.repo.SkipUnfinishedItemsForTask(txCtx, task.ID, "task canceled")
		if err != nil {
			return err
		}
		return u.repo.IncrementProgress(txCtx, task.ID, domainmigration.ProgressDelta{SkippedObjects: int32(skipped)})
	}); err != nil {
		return fmt.Errorf("cancel migration: %w", err)
	}
	u.activeItems.Range(func(_, value any) bool {
		run := value.(migrationItemRun)
		if run.taskID == task.ID {
			run.cancel()
		}
		return true
	})

	_ = u.writeAudit(ctx, principal, "migration.cancel", true, map[string]any{
		"task_id":    task.ID,
		"library_id": task.LibraryID,
	})
	slog.InfoContext(ctx, "migration.cancel", "task_id", task.ID, "library_id", task.LibraryID)
	return nil
}

// GetTask 查询单个任务（actor 校验）。
func (u *MigrationUseCase) GetTask(ctx context.Context, principal actor.Actor, taskID string) (domainmigration.Task, error) {
	return u.loadTask(ctx, principal, taskID)
}

// ListTasksFilter 与 repo 同名结构对齐，便于 handler 透传。
type ListTasksFilter = migrationpg.ListTasksFilter

// ListTasks 列出 actor 在指定 library 下的迁移任务。
func (u *MigrationUseCase) ListTasks(ctx context.Context, principal actor.Actor, filter ListTasksFilter) ([]domainmigration.Task, error) {
	if filter.LibraryID > 0 {
		if err := u.authorize(ctx, principal, uint64(filter.LibraryID), authz.ActionRead); err != nil {
			return nil, err
		}
	} else {
		filter.OpenLibrariesOnly = true
	}
	filter.ActorID = principal.ID
	return u.repo.ListTasks(ctx, filter)
}

// ListTaskItems 列出任务下的子项。
func (u *MigrationUseCase) ListTaskItems(ctx context.Context, principal actor.Actor, taskID string) ([]domainmigration.TaskItem, error) {
	if _, err := u.loadTask(ctx, principal, taskID); err != nil {
		return nil, err
	}
	return u.repo.ListItemsByTask(ctx, taskID)
}

// StorageDistribution 给迁移 dialog 返回当前节点子树的 provider 分布。
func (u *MigrationUseCase) StorageDistribution(ctx context.Context, principal actor.Actor, libraryID, rootNodeID int64) ([]migrationpg.ProviderDistribution, error) {
	if err := u.authorizeDistribution(ctx, principal, libraryID, rootNodeID); err != nil {
		return nil, err
	}
	return u.repo.CountStorageDistribution(ctx, libraryID, rootNodeID)
}

// BucketDistribution 返回节点的子目录数及有效文件的记录位置，无需访问对象存储。
func (u *MigrationUseCase) BucketDistribution(
	ctx context.Context, principal actor.Actor, libraryID, rootNodeID int64,
) (*domainmigration.BucketDistribution, error) {
	if err := u.authorizeDistribution(ctx, principal, libraryID, rootNodeID); err != nil {
		return nil, err
	}
	result, err := u.repo.CountBucketDistribution(ctx, libraryID, rootNodeID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrNotFound
	}
	return result, err
}

func (u *MigrationUseCase) authorizeDistribution(ctx context.Context, principal actor.Actor, libraryID, rootNodeID int64) error {
	if libraryID <= 0 || rootNodeID <= 0 {
		return fmt.Errorf("%w: libraryId and rootNodeId are required", ErrInvalidArgument)
	}
	return u.authorize(ctx, principal, uint64(libraryID), authz.ActionRead)
}

// loadTask 拉取任务并做 actor 校验，actor 不一致按 ErrNotFound 返回防枚举。
func (u *MigrationUseCase) loadTask(ctx context.Context, principal actor.Actor, taskID string) (domainmigration.Task, error) {
	id := strings.TrimSpace(taskID)
	if id == "" {
		return domainmigration.Task{}, fmt.Errorf("%w: taskId is required", ErrInvalidArgument)
	}
	task, err := u.repo.GetTask(ctx, id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return domainmigration.Task{}, fmt.Errorf("%w: migration task not found", ErrNotFound)
		}
		return domainmigration.Task{}, err
	}
	if task.ActorID != principal.ID {
		return domainmigration.Task{}, fmt.Errorf("%w: migration task not found", ErrNotFound)
	}
	if err := u.authorize(ctx, principal, uint64(task.LibraryID), authz.ActionRead); err != nil {
		return domainmigration.Task{}, err
	}
	return task, nil
}

func (u *MigrationUseCase) authorize(ctx context.Context, principal actor.Actor, libraryID uint64, action authz.Action) error {
	if u.authorizer == nil {
		return nil
	}
	return u.authorizer.Authorize(ctx, principal, authz.Resource{
		Kind: "library",
		ID:   fmt.Sprintf("%d", libraryID),
	}, action)
}

func (u *MigrationUseCase) writeAudit(ctx context.Context, principal actor.Actor, action string, success bool, metadata map[string]any) error {
	if u.auditLog == nil {
		return nil
	}
	return u.auditLog.Write(ctx, audit.Event{
		Actor:      principal,
		Action:     action,
		Resource:   "migration_task",
		Success:    success,
		OccurredAt: time.Now().UTC(),
		Metadata:   metadata,
	})
}

// processItem 是 worker 单次处理一个子项的核心逻辑。
//
// 流程：复制 → 校验 → 在事务内交换 storage_object 引用 → 标记 done → 异步删源（best effort）。
// 任何步骤失败都会标记 item failed 并把错误写到 error_message，不影响其他子项。
func (u *MigrationUseCase) processItem(ctx context.Context, item domainmigration.TaskItem) error {
	ctx, cancel := context.WithCancel(ctx)
	u.activeItems.Store(item.ID, migrationItemRun{taskID: item.TaskID, cancel: cancel})
	defer func() {
		u.activeItems.Delete(item.ID)
		cancel()
	}()
	task, err := u.repo.GetTask(ctx, item.TaskID)
	if err != nil {
		return u.failItem(ctx, item, fmt.Errorf("get task: %w", err))
	}
	if task.IsTerminal() {
		return nil
	}

	// 1. 准备 source / target store。
	sourceStore, err := u.registry.Get(item.SourceProvider)
	if err != nil {
		return u.failItem(ctx, item, fmt.Errorf("source provider %q: %w", item.SourceProvider, err))
	}
	if sourceStore.Bucket() != item.SourceBucket {
		return u.failItem(ctx, item, errors.New("source bucket differs from configured provider"))
	}
	targetStore, err := u.registry.Get(task.TargetProvider)
	if err != nil {
		return u.failItem(ctx, item, fmt.Errorf("target provider %q: %w", task.TargetProvider, err))
	}

	// 2. 流式复制：source.GetObject → target.Upload。
	srcReader, srcInfo, err := sourceStore.GetObject(ctx, item.SourceKey)
	if err != nil {
		return u.failItem(ctx, item, fmt.Errorf("get source object: %w", err))
	}
	defer func() { _ = srcReader.Close() }()

	contentType := srcInfo.ContentType
	if contentType == "" {
		contentType = defaultUploadContentType
	}
	progress := newMigrationProgressReader(srcReader, item.FileSize, func(delta int64) error {
		return u.repo.RecordStreamedBytes(ctx, task.ID, delta)
	})
	if err := targetStore.Upload(ctx, item.TargetKey, progress, srcInfo.Size, contentType); err != nil {
		// 即使上传回执丢失，子项独有的目标 key 此时也还未绑定到任何文件。
		_ = deleteMigrationObject(ctx, targetStore, item.TargetKey)
		return u.failItem(ctx, item, fmt.Errorf("upload to target: %w", err))
	}

	// 3. 校验：HEAD 目标对象，比对大小是否一致。
	targetInfo, err := targetStore.StatObject(ctx, item.TargetKey)
	if err != nil {
		_ = deleteMigrationObject(ctx, targetStore, item.TargetKey)
		return u.failItem(ctx, item, fmt.Errorf("stat target object: %w", err))
	}
	if targetInfo.Size != item.FileSize {
		_ = deleteMigrationObject(ctx, targetStore, item.TargetKey)
		return u.failItem(ctx, item, fmt.Errorf("target size %d != expected %d", targetInfo.Size, item.FileSize))
	}

	// 4. 事务：插入新 storage_object → 切 node_files 引用 → 软删旧 storage_object → 标记 item done → 任务进度自增。
	var newStorageObjectID int64
	errTaskFinished := errors.New("migration task already finished")
	err = u.tx.WithinTx(ctx, func(txCtx context.Context) error {
		active, err := u.repo.LockActiveTask(txCtx, task.ID)
		if err != nil {
			return err
		}
		if !active {
			return errTaskFinished
		}
		swapID, swapErr := u.repo.SwapStorageObject(txCtx, migrationpg.SwapInput{
			OldStorageObjectID: item.StorageObjectID,
			LibraryID:          task.LibraryID,
			SourceProvider:     item.SourceProvider,
			SourceBucket:       item.SourceBucket,
			SourceKey:          item.SourceKey,
			TargetProvider:     task.TargetProvider,
			TargetBucket:       targetStore.Bucket(),
			TargetKey:          item.TargetKey,
			ContentLength:      targetInfo.Size,
			ContentType:        targetInfo.ContentType,
			ETag:               targetInfo.ETag,
		})
		if swapErr != nil {
			return swapErr
		}
		if err := u.repo.MarkItemDone(txCtx, item.ID, swapID); err != nil {
			return err
		}
		if err := u.repo.IncrementProgress(txCtx, task.ID, domainmigration.ProgressDelta{
			CompletedObjects: 1,
			TransferredBytes: item.FileSize - progress.reported,
			CurrentObjectKey: item.TargetKey,
		}); err != nil {
			return err
		}
		_, _, err = u.repo.AggregateTaskProgressIfFinal(txCtx, task.ID)
		if err == nil {
			newStorageObjectID = swapID
		}
		return err
	})
	if err != nil && newStorageObjectID != 0 {
		// 事务体完成后仍可能丢失 COMMIT 回执。先等子项行锁释放，再决定可清理哪一份。
		checkCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		committed, checkErr := u.repo.ConfirmItemSwap(checkCtx, item.ID, newStorageObjectID)
		stop()
		if checkErr != nil {
			slog.ErrorContext(ctx, "migration.item.commit_unknown", "task_id", task.ID, "item_id", item.ID,
				"commit_error", err, "check_error", checkErr)
			return fmt.Errorf("migration commit outcome unknown: %w", checkErr)
		}
		if committed {
			err = nil
		}
	}
	if err != nil {
		// 事务回滚：尝试回收已上传的目标对象，避免孤儿。子项标记 failed。
		_ = deleteMigrationObject(ctx, targetStore, item.TargetKey)
		if errors.Is(err, errTaskFinished) {
			return nil
		}
		return u.failItem(ctx, item, fmt.Errorf("swap storage object: %w", err))
	}

	// 5. 异步删源（best effort，失败仅 warn）。v1 立即删源策略，孤儿等 v1.1 sweeper 收尾。
	if err := deleteMigrationObject(ctx, sourceStore, item.SourceKey); err != nil {
		slog.WarnContext(ctx, "migration.item.source_delete_failed",
			"task_id", task.ID,
			"item_id", item.ID,
			"source_provider", item.SourceProvider,
			"source_key", item.SourceKey,
			"error", err,
		)
	}

	_ = u.writeAudit(ctx, actor.System("migration-worker"), "migration.item.done", true, map[string]any{
		"task_id":               task.ID,
		"item_id":               item.ID,
		"library_id":            task.LibraryID,
		"old_storage_object_id": item.StorageObjectID,
		"new_storage_object_id": newStorageObjectID,
		"source_provider":       item.SourceProvider,
		"target_provider":       task.TargetProvider,
		"target_key":            item.TargetKey,
		"file_size":             item.FileSize,
	})
	slog.InfoContext(ctx, "migration.item.done",
		"task_id", task.ID,
		"item_id", item.ID,
		"new_storage_object_id", newStorageObjectID,
	)

	return nil
}

func deleteMigrationObject(ctx context.Context, store storage.ObjectStorage, key string) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	return store.Delete(cleanupCtx, key)
}

func (u *MigrationUseCase) failItem(ctx context.Context, item domainmigration.TaskItem, cause error) error {
	// 传输本身超时后仍需以独立的短时上下文记录失败。
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	msg := cause.Error()
	var active bool
	err := u.tx.WithinTx(finishCtx, func(txCtx context.Context) error {
		var err error
		active, err = u.repo.LockActiveTask(txCtx, item.TaskID)
		if err != nil || !active {
			return err
		}
		if err := u.repo.MarkItemFailed(txCtx, item.ID, msg); err != nil {
			return err
		}
		if err := u.repo.IncrementProgress(txCtx, item.TaskID, domainmigration.ProgressDelta{FailedObjects: 1}); err != nil {
			return err
		}
		_, _, err = u.repo.AggregateTaskProgressIfFinal(txCtx, item.TaskID)
		return err
	})
	if err != nil {
		slog.WarnContext(finishCtx, "migration.mark_failed_error", "item_id", item.ID, "error", err)
	} else if !active {
		return nil
	}
	slog.WarnContext(ctx, "migration.item.failed",
		"task_id", item.TaskID,
		"item_id", item.ID,
		"source_key", item.SourceKey,
		"target_key", item.TargetKey,
		"error", msg,
	)
	return cause
}
