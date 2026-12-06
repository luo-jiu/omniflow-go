package repository

import (
	"context"
	"fmt"

	pgmodel "omniflow-go/internal/repository/postgres/model"

	"gorm.io/gorm/clause"
)

// SwapInput 表示一次 storage_object 物理切换所需的全部参数。
type SwapInput struct {
	OldStorageObjectID int64
	LibraryID          int64
	SourceProvider     string
	SourceBucket       string
	SourceKey          string
	TargetProvider     string
	TargetBucket       string
	TargetKey          string
	ContentLength      int64
	ContentType        string
	ETag               string
}

// SwapStorageObject 在事务内完成「插入新 storage_object → 切 node_files 引用 → 软删旧 storage_object」三步。
//
// 调用方必须自己用 GormTransactor.WithinTx 包住调用，仓储不私自起事务。
// 返回新插入的 storage_object_id。
func (r *MigrationRepository) SwapStorageObject(
	ctx context.Context,
	in SwapInput,
) (int64, error) {
	db := r.dbWithContext(ctx)

	var source pgmodel.StorageObject
	if err := db.Where("id = ? AND library_id = ?", in.OldStorageObjectID, in.LibraryID).
		Clauses(clause.Locking{Strength: "UPDATE"}).First(&source).Error; err != nil {
		return 0, mapDBError(err)
	}
	// 保存编辑内容会更新同一行的物理定位；不能用排队时复制的旧内容覆盖这次编辑。
	if source.Provider != in.SourceProvider || source.Bucket != in.SourceBucket ||
		source.ObjectKey != in.SourceKey || source.ContentLength != in.ContentLength {
		return 0, fmt.Errorf("%w: migration source changed", ErrConflict)
	}
	// 旧数据若有跨库引用，保留源对象，由用户修复绑定后重试。
	var foreignFiles []int64
	if err := db.Model(&pgmodel.NodeFile{}).
		Where("storage_object_id = ? AND library_id <> ?", source.ID, in.LibraryID).
		Limit(1).Pluck("file_id", &foreignFiles).Error; err != nil {
		return 0, mapDBError(err)
	}
	if len(foreignFiles) != 0 {
		return 0, fmt.Errorf("%w: migration source has references in another library", ErrConflict)
	}
	newRow := &pgmodel.StorageObject{
		LibraryID:      in.LibraryID,
		Provider:       in.TargetProvider,
		Bucket:         in.TargetBucket,
		ObjectKey:      in.TargetKey,
		ContentLength:  in.ContentLength,
		ChecksumSha256: source.ChecksumSha256,
		Extra:          "{}",
	}
	if in.ContentType != "" {
		ct := in.ContentType
		newRow.ContentType = &ct
	}
	if in.ETag != "" {
		etag := in.ETag
		newRow.Etag = &etag
	}
	if err := db.Create(newRow).Error; err != nil {
		return 0, mapDBError(err)
	}

	// 切引用：所有指向旧 storage_object 的 node_files 一起切到新 id。
	// 即便有多个 node 共享同一物理对象，也保证一次性原子切换。
	swapped := db.
		Model(&pgmodel.NodeFile{}).
		Where("library_id = ? AND storage_object_id = ?", in.LibraryID, in.OldStorageObjectID).
		Update("storage_object_id", newRow.ID)
	if swapped.Error != nil {
		return 0, mapDBError(swapped.Error)
	}
	if swapped.RowsAffected == 0 {
		return 0, fmt.Errorf("迁移源对象已无本库文件引用")
	}

	// 软删旧 storage_object。GORM 的 DeletedAt 字段会触发 soft delete。
	if err := db.
		Where("id = ? AND library_id = ?", in.OldStorageObjectID, in.LibraryID).
		Delete(&pgmodel.StorageObject{}).Error; err != nil {
		return 0, mapDBError(err)
	}

	return newRow.ID, nil
}
