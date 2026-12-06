package repository

import (
	"context"
	"encoding/json"
	"errors"

	"gorm.io/gorm"
	domainnode "omniflow-go/internal/domain/node"
	"omniflow-go/internal/repository/postgres/impl/txctx"
	"omniflow-go/internal/repository/postgres/model"
	"omniflow-go/internal/storage"
)

// 同一个 key 可能由历史桶别名访问。其它目录记录（含软删除）也必须参与物理对象保护。
const mountedLocatorOverlap = `EXISTS (SELECT 1 FROM storage_objects other
	WHERE other.id <> o.id AND other.object_key = o.object_key
	AND (other.bucket=o.bucket OR other.bucket='' OR lower(other.provider)=lower(o.provider)))`

const mountedTransferBusy = `(EXISTS (SELECT 1 FROM upload_sessions u
	WHERE u.storage_key = o.object_key AND u.status <> 'committed')
	OR EXISTS (SELECT 1 FROM migration_task_items i JOIN migration_tasks t ON t.id=i.task_id
	WHERE t.status IN ('pending','running') AND i.status IN ('pending','running')
	AND (i.storage_object_id=o.id OR i.target_storage_object_id=o.id
		OR i.source_key=o.object_key OR i.target_key=o.object_key)))`

const mountedObjectFields = `o.id, o.provider, o.bucket, o.object_key, COALESCE(o.version_id,'') AS version_id,
	COALESCE(o.etag,'') AS etag, COALESCE(o.checksum_sha256,'') AS checksum_sha256, o.content_length`

func lockMountedCleanupTables(db *gorm.DB, folder bool) error {
	// 防止同一物理 key 在核对与删除之间被新增引用；无关联外键的迁移/上传记录同样需要保护。
	// NOWAIT 让活跃写入优先。其它请求仍可读取目录。
	tables := "storage_objects, node_files, upload_sessions, migration_task_items, migration_tasks"
	if folder {
		tables += ", nodes, node_copy_tasks"
	}
	if err := db.Exec("SET LOCAL lock_timeout = '2s'").Error; err != nil {
		return err
	}
	err := db.Exec("LOCK TABLE " + tables + " IN SHARE ROW EXCLUSIVE MODE NOWAIT").Error
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) && pgErr.SQLState() == "55P03" {
		return ErrConflict
	}
	return err
}

// PrepareMountedCleanup 在同一事务下固定核对目录及所有引用，仅返回清理需要的记录。
func (r *NodeRepository) PrepareMountedCleanup(ctx context.Context, libraryID, folderID uint64) ([]storage.MountedCleanupObject, error) {
	tx, ok := txctx.FromContext(ctx)
	if !ok || libraryID == 0 || folderID == 0 {
		return nil, ErrInvalidState
	}
	db := tx.WithContext(ctx)
	if err := lockMountedCleanupTables(db, true); err != nil {
		return nil, err
	}
	root, err := r.findLibraryRootNode(ctx, libraryID)
	if err != nil {
		return nil, mapDBError(err)
	}
	var folder model.Node
	if err := db.Select("id", "parent_id", "node_type").Where("id = ? AND library_id = ?", folderID, libraryID).First(&folder).Error; err != nil {
		return nil, mapDBError(err)
	}
	if folder.NodeType != nodeTypeDirectory || folder.ParentID == nil || *folder.ParentID != root.ID {
		return nil, ErrConflict
	}
	var childCount int64
	if err := db.Unscoped().Model(&model.Node{}).Where("parent_id = ?", folderID).Count(&childCount).Error; err != nil {
		return nil, err
	}
	if childCount == 0 {
		return nil, ErrConflict
	}
	type candidate struct {
		storage.MountedCleanupObject
		Busy bool
	}
	var rows []candidate
	err = db.Raw(`SELECT `+mountedObjectFields+`, n.id AS node_id,
		EXISTS (SELECT 1 FROM node_files f2 WHERE f2.storage_object_id=o.id AND f2.file_id<>n.id) AS shared,
		`+mountedLocatorOverlap+` AS keep_bytes, `+mountedTransferBusy+` AS busy
		FROM nodes n JOIN node_files f ON f.file_id=n.id AND f.library_id=n.library_id
		JOIN storage_objects o ON o.id=f.storage_object_id AND o.library_id=f.library_id
		WHERE n.library_id=? AND n.parent_id=? AND n.deleted_at IS NULL AND n.node_type=1 AND o.deleted_at IS NULL
		AND n.name=('recovered-'||o.id::text) AND f.file_size=o.content_length
		AND o.bucket<>'' AND o.object_key<>'' AND o.extra->'mountedCleanup' IS NULL
		AND NOT EXISTS (SELECT 1 FROM nodes child WHERE child.parent_id=n.id)
		ORDER BY n.id`, libraryID, folderID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	if int64(len(rows)) != childCount {
		return nil, ErrConflict
	}
	result := make([]storage.MountedCleanupObject, len(rows))
	ids := []uint64{folderID}
	for i, row := range rows {
		if row.Busy {
			return nil, ErrConflict
		}
		result[i] = row.MountedCleanupObject
		ids = append(ids, row.NodeID)
	}
	var busy bool
	idArray := transferIDArray(ids)
	err = db.Raw(`SELECT EXISTS(SELECT 1 FROM upload_sessions WHERE parent_id=ANY(?::bigint[]) AND status<>'committed')
		OR EXISTS(SELECT 1 FROM node_copy_tasks WHERE state='running'
			AND (source_node_id=ANY(?::bigint[]) OR parent_id=ANY(?::bigint[])))
		OR EXISTS(SELECT 1 FROM migration_tasks WHERE status IN ('pending','running') AND root_node_id=ANY(?::bigint[]))`,
		idArray, idArray, idArray, idArray).Scan(&busy).Error
	if err != nil {
		return nil, err
	}
	if busy {
		return nil, ErrConflict
	}
	if err := checkMountedCoverReferences(db, ids); err != nil {
		return nil, err
	}
	return result, nil
}

func checkMountedCoverReferences(db *gorm.DB, ids []uint64) error {
	removing := make(map[uint64]bool, len(ids))
	for _, id := range ids {
		removing[id] = true
	}
	// 只取封面引用字段，包括回收站节点。
	var batch []model.Node
	return db.Unscoped().Select(`id, jsonb_build_object('coverNodeId', view_meta->'coverNodeId',
		'__omniflowViewerStateV1',jsonb_build_object('comicArchiveCard',jsonb_build_object(
		'coverNodeId',card->'coverNodeId','cover_node_id',card->'cover_node_id'))) AS view_meta`).
		Joins(`CROSS JOIN LATERAL (SELECT COALESCE(view_meta->'__omniflowViewerStateV1',view_meta->'__omniflow_viewer_state_v1') AS viewer) v
			CROSS JOIN LATERAL (SELECT COALESCE(viewer->'comicArchiveCard',viewer->'comic_archive_card') AS card) c`).
		Where("id <> ALL(?::bigint[])", transferIDArray(ids)).
		Where("view_meta -> 'coverNodeId' IS NOT NULL OR view_meta -> '__omniflowViewerStateV1' IS NOT NULL OR view_meta -> '__omniflow_viewer_state_v1' IS NOT NULL").
		FindInBatches(&batch, 200, func(_ *gorm.DB, _ int) error {
			for _, n := range batch {
				if removing[domainnode.ArchiveCoverNodeID(n.ViewMeta, "VIDEO")] ||
					removing[domainnode.ArchiveCoverNodeID(n.ViewMeta, "COMIC")] {
					return ErrConflict
				}
			}
			return nil
		}).Error
}

func expectMountedRows(result *gorm.DB, n int) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != int64(n) {
		return ErrConflict
	}
	return nil
}

// DeleteMountedCleanupRecords 清除核对节点，共用对象保留。待清理原件的定位与目录移除同步提交。
func (r *NodeRepository) DeleteMountedCleanupRecords(ctx context.Context, libraryID, folderID uint64,
	objects []storage.MountedCleanupObject, ticket storage.MountedCleanupTicket) error {
	tx, ok := txctx.FromContext(ctx)
	if !ok || libraryID == 0 || folderID == 0 || ticket.FolderID != folderID || ticket.Plan == "" ||
		ticket.StorageBinding == "" || ticket.DeleteBytesFrom == "" || ticket.KeepBytesFrom == "" || ticket.DeleteBytesFrom == ticket.KeepBytesFrom || len(objects) == 0 {
		return ErrInvalidState
	}
	db := tx.WithContext(ctx)
	files := make([]uint64, 0, len(objects))
	var forgetIDs, pendingIDs []int64
	stamps := make(map[int64]string)
	for _, obj := range objects {
		if obj.Provider != ticket.DeleteBytesFrom && obj.Provider != ticket.KeepBytesFrom {
			return ErrConflict
		}
		files = append(files, obj.NodeID)
		if obj.Shared {
			continue
		}
		if obj.Provider == ticket.DeleteBytesFrom && !obj.KeepBytes {
			if obj.PurgeStamp == "" {
				return ErrInvalidState
			}
			pendingIDs = append(pendingIDs, obj.ID)
			stamps[obj.ID] = obj.PurgeStamp
		} else {
			forgetIDs = append(forgetIDs, obj.ID)
		}
	}
	// 按确切 ID 删除；节点外键清理 node_files 和本节点派生行。其它目录的关系不在本次写入集合。
	if err := expectMountedRows(db.Unscoped().Where("library_id=? AND parent_id=? AND id IN ? AND deleted_at IS NULL",
		libraryID, folderID, files).Delete(&model.Node{}), len(files)); err != nil {
		return err
	}
	if err := expectMountedRows(db.Unscoped().Where("id=? AND library_id=? AND deleted_at IS NULL",
		folderID, libraryID).Delete(&model.Node{}), 1); err != nil {
		return err
	}
	if len(forgetIDs) > 0 {
		if err := expectMountedRows(db.Unscoped().Where("library_id=? AND id IN ? AND deleted_at IS NULL", libraryID, forgetIDs).
			Where(noFileBinding).Delete(&model.StorageObject{}), len(forgetIDs)); err != nil {
			return err
		}
	}
	if len(pendingIDs) > 0 {
		receipt, err := json.Marshal(ticket)
		if err != nil {
			return err
		}
		perObject, err := json.Marshal(stamps)
		if err != nil {
			return err
		}
		update := db.Model(&model.StorageObject{}).Where("library_id=? AND provider=? AND id IN ?", libraryID, ticket.DeleteBytesFrom, pendingIDs).
			Where(noFileBinding).Where("jsonb_typeof(extra)='object' AND extra->'mountedCleanup' IS NULL").
			Updates(map[string]any{"deleted_at": gorm.Expr("now()"), "extra": gorm.Expr("extra || jsonb_build_object('mountedCleanup', ?::jsonb, 'mountedCleanupStamp', ?::jsonb -> id::text)", string(receipt), string(perObject))})
		if err := expectMountedRows(update, len(pendingIDs)); err != nil {
			return err
		}
	}
	return db.Exec("SET CONSTRAINTS ALL IMMEDIATE").Error
}
