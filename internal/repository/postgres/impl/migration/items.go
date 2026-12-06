package repository

import (
	"context"
	"errors"
	"time"

	domain "omniflow-go/internal/domain/migration"
	pgmodel "omniflow-go/internal/repository/postgres/model"

	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ClaimNextItem 用 FOR UPDATE SKIP LOCKED 抢一个 pending 子项并置为 running。
//
// 这里使用 raw SQL 是因为 PostgreSQL 的 SKIP LOCKED 子句在 gorm.io/gen 没有原生表达，
// 强行套链式写法既绕又容易写错。集中收敛在本方法、参数化、注释解释原因，
// 符合 AGENTS.md "递归 / 复杂聚合或确实更清楚的少数场景" 豁免条款。
//
// 行为：
//   - 在非终态任务中找出最早的 pending 子项，同时锁住任务和子项；
//   - 若被其他 worker 锁住则跳过，找下一条；
//   - 没有可领的子项时返回 (zero, false, nil)；
//   - 在同一条语句中把子项和父任务置为 running，首次领取时记录任务开始时间。
func (r *MigrationRepository) ClaimNextItem(ctx context.Context) (domain.TaskItem, bool, error) {
	const claimSQL = `
		WITH picked AS (
			SELECT item.id
			FROM migration_task_items AS item
			JOIN migration_tasks AS task ON task.id = item.task_id
			WHERE item.status = 'pending' AND task.status IN ('pending', 'running')
			ORDER BY item.id
			LIMIT 1
			FOR UPDATE OF task, item SKIP LOCKED
		), claimed AS (
			UPDATE migration_task_items AS item
			SET status = 'running', started_at = ?
			FROM picked WHERE item.id = picked.id
			RETURNING item.*
		), started AS (
			UPDATE migration_tasks AS task
			SET status = 'running', started_at = COALESCE(task.started_at, claimed.started_at),
			    updated_at = claimed.started_at
			FROM claimed WHERE task.id = claimed.task_id AND task.status = 'pending'
		)
		SELECT * FROM claimed
	`
	var row pgmodel.MigrationTaskItem
	now := time.Now().UTC()
	if err := r.dbWithContext(ctx).
		Raw(claimSQL, now).
		Scan(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.TaskItem{}, false, nil
		}
		return domain.TaskItem{}, false, err
	}
	if row.ID == 0 {
		return domain.TaskItem{}, false, nil
	}
	return itemToDomain(&row), true, nil
}

// MarkItemDone 把子项置为 done 并填 target_storage_object_id。
func (r *MigrationRepository) MarkItemDone(
	ctx context.Context,
	itemID, targetStorageObjectID int64,
) error {
	now := time.Now().UTC()
	return r.dbWithContext(ctx).
		Model(&pgmodel.MigrationTaskItem{}).
		Where("id = ?", itemID).
		Updates(map[string]any{
			"status":                   domain.ItemStatusDone,
			"target_storage_object_id": nullableInt64Ptr(targetStorageObjectID),
			"finished_at":              now,
			"error_message":            "",
		}).Error
}

// MarkItemFailed 把子项置为 failed 并写错误信息。
func (r *MigrationRepository) MarkItemFailed(
	ctx context.Context,
	itemID int64,
	errorMessage string,
) error {
	now := time.Now().UTC()
	return r.dbWithContext(ctx).
		Model(&pgmodel.MigrationTaskItem{}).
		Where("id = ?", itemID).
		Updates(map[string]any{
			"status":        domain.ItemStatusFailed,
			"finished_at":   now,
			"error_message": errorMessage,
		}).Error
}

// SkipUnfinishedItemsForTask 在取消事务中跳过所有尚未切换文件引用的子项。
func (r *MigrationRepository) SkipUnfinishedItemsForTask(
	ctx context.Context,
	taskID, reason string,
) (int64, error) {
	now := time.Now().UTC()
	res := r.dbWithContext(ctx).
		Model(&pgmodel.MigrationTaskItem{}).
		Where("task_id = ? AND status IN ?", taskID, []string{domain.ItemStatusPending, domain.ItemStatusRunning}).
		Updates(map[string]any{
			"status":        domain.ItemStatusSkipped,
			"finished_at":   now,
			"error_message": reason,
		})
	if res.Error != nil {
		return 0, res.Error
	}
	return res.RowsAffected, nil
}

// ListItemsByTask 列出任务下所有子项。
func (r *MigrationRepository) ListItemsByTask(
	ctx context.Context,
	taskID string,
) ([]domain.TaskItem, error) {
	var rows []*pgmodel.MigrationTaskItem
	if err := r.dbWithContext(ctx).
		Where("task_id = ?", taskID).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return lo.Map(rows, func(row *pgmodel.MigrationTaskItem, _ int) domain.TaskItem {
		return itemToDomain(row)
	}), nil
}

// ConfirmItemSwap 等待原事务结束，并使用子项与新对象在同一事务内写入的回执判定提交结果。
func (r *MigrationRepository) ConfirmItemSwap(ctx context.Context, itemID, targetID int64) (bool, error) {
	var row pgmodel.MigrationTaskItem
	if err := r.dbWithContext(ctx).Select("status", "target_storage_object_id").
		Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", itemID).Take(&row).Error; err != nil {
		return false, mapDBError(err)
	}
	if row.Status == domain.ItemStatusDone && row.TargetStorageObjectID != nil && *row.TargetStorageObjectID == targetID {
		return true, nil
	}
	if row.Status != domain.ItemStatusDone && row.TargetStorageObjectID == nil {
		return false, nil
	}
	return false, ErrConflict
}
