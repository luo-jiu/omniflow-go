package repository

import (
	"fmt"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	domainmigration "omniflow-go/internal/domain/migration"
	domainnode "omniflow-go/internal/domain/node"
	pgmodel "omniflow-go/internal/repository/postgres/model"
)

// 查询两端明确配置的封面引用。缺省封面由目录实时推导，无需迁移。
func checkTransferReferences(db *gorm.DB, source uint64, nodes map[int64]pgmodel.Node, ids []int64) error {
	checkCover := func(n pgmodel.Node) error {
		_, moving := nodes[n.ID]
		// 文件自身可能是 DEF，但在音频或视频目录中配置了顶层封面。
		for _, kind := range []string{"VIDEO", "COMIC"} {
			id := domainnode.ArchiveCoverNodeID(n.ViewMeta, kind)
			if id == 0 {
				continue
			}
			if _, coverMoves := nodes[int64(id)]; coverMoves != moving {
				return fmt.Errorf("%w: 「%s」与其指定封面必须一起移动", ErrConflict, n.Name)
			}
		}
		return nil
	}
	for _, n := range nodes {
		if err := checkCover(n); err != nil {
			return err
		}
	}
	var batch []pgmodel.Node
	err := db.Unscoped().Select("id", "name", "view_meta").Where("library_id = ? AND id <> ALL(?::bigint[])", source, transferIDArray(ids)).
		Where("view_meta -> 'coverNodeId' IS NOT NULL OR view_meta -> '__omniflowViewerStateV1' IS NOT NULL OR view_meta -> '__omniflow_viewer_state_v1' IS NOT NULL").
		FindInBatches(&batch, 200, func(_ *gorm.DB, _ int) error {
			for _, n := range batch {
				if err := checkCover(n); err != nil {
					return err
				}
			}
			return nil
		}).Error
	if err != nil {
		return err
	}
	var count int64
	if err = db.Model(&pgmodel.UploadSession{}).Where("library_id = ? AND parent_id = ANY(?::bigint[]) AND status = 'pending' AND (expires_at > CURRENT_TIMESTAMP OR client_operation_id IS NOT NULL)", source, transferIDArray(ids)).Limit(1).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("%w: 目录中有未完成的上传，请完成或取消后重试", ErrConflict)
	}
	// 旧路径投影未被当前 Go 后端维护，有真实投影的旧节点不能留下错误路径。
	for _, table := range []string{"file_ancestors", "file_path_cache"} {
		if !db.Migrator().HasTable(table) {
			continue
		}
		if err := db.Table(table).Where("file_id = ANY(?::bigint[])", transferIDArray(ids)).Limit(1).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("%w: 文件含旧版路径索引，暂不能跨仓库移动", ErrConflict)
		}
	}
	return nil
}

func transferFileBindings(db *gorm.DB, source, target uint64, ids []int64) error {
	var files []pgmodel.NodeFile
	if err := db.Where("file_id = ANY(?::bigint[])", transferIDArray(ids)).Order("file_id").Clauses(clause.Locking{Strength: "UPDATE"}).Find(&files).Error; err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}
	seen := map[int64]bool{}
	var objects []int64
	for _, file := range files {
		if file.LibraryID != int64(source) {
			return fmt.Errorf("%w: 文件元数据归属异常", ErrConflict)
		}
		if !seen[file.StorageObjectID] {
			seen[file.StorageObjectID] = true
			objects = append(objects, file.StorageObjectID)
		}
	}
	var locked []pgmodel.StorageObject
	if err := db.Select("id").Where("library_id = ? AND id = ANY(?::bigint[])", source, transferIDArray(objects)).Order("id").Clauses(clause.Locking{Strength: "UPDATE"}).Find(&locked).Error; err != nil {
		return err
	}
	if len(locked) != len(objects) {
		return fmt.Errorf("%w: 文件的存储记录缺失或归属异常", ErrConflict)
	}
	var count int64
	if err := db.Model(&pgmodel.NodeFile{}).Where("storage_object_id = ANY(?::bigint[]) AND file_id <> ALL(?::bigint[])", transferIDArray(objects), transferIDArray(ids)).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("%w: 还有其他文件共用同一个存储对象，请一起移动", ErrConflict)
	}
	if err := db.Model(&pgmodel.MigrationTaskItem{}).Where("storage_object_id = ANY(?::bigint[]) AND status IN ?", transferIDArray(objects), []string{domainmigration.ItemStatusPending, domainmigration.ItemStatusRunning}).
		Where("task_id IN (?)", db.Model(&pgmodel.MigrationTask{}).Select("id").Where("status IN ?", []string{domainmigration.TaskStatusPending, domainmigration.TaskStatusRunning})).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("%w: 文件正在迁移存储，请等迁移完成后重试", ErrConflict)
	}
	if err := db.Model(&pgmodel.StorageObject{}).Where("library_id = ? AND id = ANY(?::bigint[])", source, transferIDArray(objects)).Update("library_id", target).Error; err != nil {
		return err
	}
	return db.Model(&pgmodel.NodeFile{}).Where("library_id = ? AND file_id = ANY(?::bigint[])", source, transferIDArray(ids)).Update("library_id", target).Error
}
