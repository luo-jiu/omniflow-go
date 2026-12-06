package repository

import (
	"context"
	"encoding/json"
	"strconv"

	"gorm.io/gorm"
	"omniflow-go/internal/repository/postgres/impl/txctx"
	"omniflow-go/internal/repository/postgres/model"
	"omniflow-go/internal/storage"
)

const pendingMountedFields = mountedObjectFields + ", COALESCE(o.extra->>'mountedCleanupStamp','') AS purge_stamp"

// PendingMountedCleanup 读取同批待清理的软删除记录；调用方必须先核对当前资料库所有者授权。
func (r *NodeRepository) PendingMountedCleanup(ctx context.Context, libraryID, folderID uint64) ([]storage.RecoveryObject, storage.MountedCleanupTicket, error) {
	var ticket storage.MountedCleanupTicket
	if libraryID == 0 || folderID == 0 {
		return nil, ticket, ErrInvalidState
	}
	var rows []struct {
		storage.RecoveryObject
		Receipt string
	}
	err := r.dbWithContext(ctx).Table("storage_objects AS o").Select(pendingMountedFields+", (o.extra->'mountedCleanup')::text AS receipt").
		Where("o.library_id=? AND o.deleted_at IS NOT NULL AND o.extra->'mountedCleanup'->>'folderId'=?",
			libraryID, strconv.FormatUint(folderID, 10)).Order("o.id").Scan(&rows).Error
	if err != nil {
		return nil, ticket, err
	}
	objects := make([]storage.RecoveryObject, len(rows))
	for i, row := range rows {
		var current storage.MountedCleanupTicket
		if err := json.Unmarshal([]byte(row.Receipt), &current); err != nil || current.FolderID != folderID ||
			row.PurgeStamp == "" || current.StorageBinding == "" || current.Plan == "" || current.KeepBytesFrom == "" ||
			current.DeleteBytesFrom != row.Provider || current.DeleteBytesFrom == current.KeepBytesFrom || (i > 0 && ticket != current) {
			return nil, storage.MountedCleanupTicket{}, ErrConflict
		}
		ticket, objects[i] = current, row.RecoveryObject
	}
	return objects, ticket, nil
}

func pendingMountedObject(db *gorm.DB, libraryID uint64, ticket storage.MountedCleanupTicket, objectID int64) (*gorm.DB, error) {
	if libraryID == 0 || ticket.FolderID == 0 || ticket.Plan == "" || ticket.StorageBinding == "" || ticket.DeleteBytesFrom == "" ||
		ticket.KeepBytesFrom == "" || ticket.DeleteBytesFrom == ticket.KeepBytesFrom || objectID <= 0 {
		return nil, ErrInvalidState
	}
	receipt, err := json.Marshal(ticket)
	if err != nil {
		return nil, err
	}
	return db.Unscoped().Where("id=? AND library_id=? AND provider=? AND deleted_at IS NOT NULL AND extra->'mountedCleanup'=?::jsonb",
		objectID, libraryID, ticket.DeleteBytesFrom, string(receipt)), nil
}

// LockPendingMountedObject 将每个待清理对象的引用检查与物理删除放在同一段短锁内。
func (r *NodeRepository) LockPendingMountedObject(ctx context.Context, libraryID uint64, ticket storage.MountedCleanupTicket, objectID int64) (*storage.RecoveryObject, error) {
	tx, ok := txctx.FromContext(ctx)
	if !ok {
		return nil, ErrInvalidState
	}
	db := tx.WithContext(ctx)
	if err := lockMountedCleanupTables(db, false); err != nil {
		return nil, err
	}
	locator, err := pendingMountedObject(db, libraryID, ticket, objectID)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		storage.RecoveryObject
		Protected bool
	}
	err = locator.Table("storage_objects AS o").Select(pendingMountedFields + `,
		(EXISTS(SELECT 1 FROM node_files f WHERE f.storage_object_id=o.id)
		 OR ` + mountedLocatorOverlap + ` OR ` + mountedTransferBusy + `) AS protected`).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		// 同批并发重试可能已完成；若 ID 仍被占用且回执不吻合，保留对象并提示冲突。
		var count int64
		if err := db.Unscoped().Model(&model.StorageObject{}).Where("id=?", objectID).Count(&count).Error; err != nil {
			return nil, err
		}
		if count == 0 {
			return nil, nil
		}
		return nil, ErrConflict
	}
	if rows[0].Protected || rows[0].PurgeStamp == "" {
		return nil, ErrConflict
	}
	return &rows[0].RecoveryObject, nil
}

// FinishPendingMountedObject 在调用方已核实物理对象消失后移除精确匹配的回执行。
func (r *NodeRepository) FinishPendingMountedObject(ctx context.Context, libraryID uint64, ticket storage.MountedCleanupTicket, objectID int64) error {
	tx, ok := txctx.FromContext(ctx)
	if !ok {
		return ErrInvalidState
	}
	locator, err := pendingMountedObject(tx.WithContext(ctx), libraryID, ticket, objectID)
	if err != nil {
		return err
	}
	return expectMountedRows(locator.Where(noFileBinding).Delete(&model.StorageObject{}), 1)
}
