package repository

import (
	"context"
	"time"

	domain "omniflow-go/internal/domain/migration"
	pgmodel "omniflow-go/internal/repository/postgres/model"

	"gorm.io/gorm"
)

// RecordStreamedBytes 累计正在传输的字节；任务进入终态后通知上传器停止读取。
func (r *MigrationRepository) RecordStreamedBytes(ctx context.Context, taskID string, delta int64) error {
	res := r.dbWithContext(ctx).Model(&pgmodel.MigrationTask{}).
		Where("id = ? AND status = ?", taskID, domain.TaskStatusRunning).
		Updates(map[string]any{
			"transferred_bytes": gorm.Expr("transferred_bytes + ?", delta),
			"updated_at":        time.Now().UTC(),
		})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrConflict
	}
	return nil
}
