package repository

import (
	"context"
	"time"

	"gorm.io/gorm/clause"
	domainnode "omniflow-go/internal/domain/node"
	pgmodel "omniflow-go/internal/repository/postgres/model"
)

// ClaimCopyTask 利用复合主键裁决多个进程并发提交同一操作。
func (r *NodeRepository) ClaimCopyTask(ctx context.Context, task domainnode.CopyTask) (bool, error) {
	row := pgmodel.NodeCopyTask{ActorID: task.ActorID, OperationID: task.OperationID, RequestHash: task.RequestHash,
		SourceNodeID: int64(task.SourceNodeID), SourceLibraryID: int64(task.SourceLibraryID),
		TargetLibraryID: int64(task.TargetLibraryID), ParentID: int64(task.ParentID),
		State: task.State, CreatedAt: task.CreatedAt}
	info := r.dbWithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	return info.RowsAffected == 1, info.Error
}

func copyTaskFromModel(row *pgmodel.NodeCopyTask) domainnode.CopyTask {
	task := domainnode.CopyTask{ActorID: row.ActorID, OperationID: row.OperationID, RequestHash: row.RequestHash,
		SourceNodeID: uint64(row.SourceNodeID), SourceLibraryID: uint64(row.SourceLibraryID),
		TargetLibraryID: uint64(row.TargetLibraryID), ParentID: uint64(row.ParentID), State: row.State,
		CreatedAt: row.CreatedAt, FinishedAt: row.FinishedAt, ErrorMessage: row.ErrorMessage,
		CopyProgress: domainnode.CopyProgress{DisplayName: row.DisplayName, TotalFiles: int(row.TotalFiles),
			CompletedFiles: int(row.CompletedFiles), TotalBytes: row.TotalBytes, TransferredBytes: row.TransferredBytes}}
	if row.Result != nil {
		task.Result = []byte(*row.Result)
	}
	return task
}

// ReadCopyTask 仅按身份和操作 ID 返回任务。
func (r *NodeRepository) ReadCopyTask(ctx context.Context, owner, operation string) (domainnode.CopyTask, error) {
	q := r.query(ctx).NodeCopyTask
	row, err := q.WithContext(ctx).Where(q.ActorID.Eq(owner), q.OperationID.Eq(operation)).First()
	if err != nil {
		return domainnode.CopyTask{}, mapDBError(err)
	}
	return copyTaskFromModel(row), nil
}

// RecentCopyTasks 为传输中心筛去快速成功任务，并保留最近任务的有界窗口。
func (r *NodeRepository) RecentCopyTasks(ctx context.Context, owner string, visibleOnly bool) ([]domainnode.CopyTask, error) {
	q := r.dbWithContext(ctx).Model(&pgmodel.NodeCopyTask{}).Where("actor_id = ?", owner)
	if visibleOnly {
		q = q.Where("state = ? OR COALESCE(finished_at, CURRENT_TIMESTAMP) - created_at >= interval '1 second'", "failed")
	}
	var rows []pgmodel.NodeCopyTask
	if err := q.Order("created_at DESC").Limit(100).Find(&rows).Error; err != nil {
		return nil, err
	}
	tasks := make([]domainnode.CopyTask, 0, len(rows))
	for i := range rows {
		tasks = append(tasks, copyTaskFromModel(&rows[i]))
	}
	return tasks, nil
}

// UpdateCopyTask 仅能推进运行中的任务。完成调用必须与副本在同一事务。
func (r *NodeRepository) UpdateCopyTask(ctx context.Context, task domainnode.CopyTask) error {
	q := r.query(ctx).NodeCopyTask
	values := map[string]any{"total_files": task.TotalFiles, "completed_files": task.CompletedFiles,
		"total_bytes": task.TotalBytes, "transferred_bytes": task.TransferredBytes, "display_name": task.DisplayName, "state": task.State}
	if task.State != "running" {
		values["finished_at"] = time.Now().UTC()
		values["error_message"] = task.ErrorMessage
		if len(task.Result) > 0 {
			values["result"] = string(task.Result)
		}
	}
	info, err := q.WithContext(ctx).Where(q.ActorID.Eq(task.ActorID), q.OperationID.Eq(task.OperationID),
		q.State.Eq("running")).Updates(values)
	if err != nil {
		return err
	}
	if info.RowsAffected != 1 {
		return ErrNotFound
	}
	return nil
}

// RetireExpiredCopyTask 显式重放时封存过期运行记录。与回执更新竞争同一行，返回后可以重新读取胜出的终态。
func (r *NodeRepository) RetireExpiredCopyTask(ctx context.Context, owner, operation string, cutoff time.Time) error {
	q := r.query(ctx).NodeCopyTask
	_, err := q.WithContext(ctx).Where(q.ActorID.Eq(owner), q.OperationID.Eq(operation),
		q.State.Eq("running"), q.CreatedAt.Lte(cutoff)).Updates(map[string]any{
		"state": "failed", "finished_at": time.Now().UTC(), "error_message": "上次复制已中断，副本未提交。可重新选择“复制到…”重试。",
	})
	return err
}
