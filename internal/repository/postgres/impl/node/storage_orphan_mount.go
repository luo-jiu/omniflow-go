package repository

import (
	"context"
	"fmt"
	"mime"
	"strconv"
	"strings"

	domainnode "omniflow-go/internal/domain/node"
	"omniflow-go/internal/repository/postgres/impl/txctx"
	"omniflow-go/internal/repository/postgres/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const mountPageSize = 256

const noFileBinding = `NOT EXISTS (SELECT 1 FROM node_files f WHERE f.storage_object_id = storage_objects.id)`

// 仅投影建立文件引用需要的元数据；存储定位和旧文件名不离开数据库。
type mountObjectRow struct {
	ID            int64
	Provider      string
	Bucket        string
	Ext           string
	ContentLength int64
	ContentType   *string
	Checksum      *string
}

func mountCandidates(db *gorm.DB, libraryID uint64) *gorm.DB {
	return db.Model(&model.StorageObject{}).Where("library_id = ?", libraryID).Where(noFileBinding)
}

func readMountPage(db *gorm.DB, libraryID uint64, ids []int64) ([]mountObjectRow, error) {
	var rows []mountObjectRow
	err := mountCandidates(db, libraryID).Where("id IN ?", ids).
		Select(`id, provider, bucket, content_length, content_type, checksum_sha256 AS checksum,
			substring(object_key from '[.]([a-zA-Z0-9]{1,16})$') AS ext`).
		Where("object_key <> '' AND bucket <> '' AND content_length >= 0 AND COALESCE(version_id, '') IN ('', 'null')").
		// 旧文件经合法跨库移动后仍保留原 key，归属以数据库为准；共享定位或未知桶可能指向他库内容。
		Where(`NOT EXISTS (SELECT 1 FROM storage_objects other
			WHERE other.id <> storage_objects.id AND other.deleted_at IS NULL
			AND other.object_key = storage_objects.object_key AND other.bucket IN (storage_objects.bucket, ''))`).
		// 刚过期的上传会由后台清理，仍须保留。
		Where(`NOT EXISTS (SELECT 1 FROM upload_sessions u
			WHERE u.storage_key = storage_objects.object_key AND u.status <> 'committed')`).
		Where(`NOT EXISTS (SELECT 1 FROM migration_task_items i JOIN migration_tasks t ON t.id = i.task_id
			WHERE t.status IN ('pending', 'running') AND i.status IN ('pending', 'running')
			AND (i.storage_object_id = storage_objects.id OR i.target_storage_object_id = storage_objects.id
				OR i.source_key = storage_objects.object_key OR i.target_key = storage_objects.object_key))`).
		Order("id").Find(&rows).Error
	return rows, err
}

func mountExtension(row mountObjectRow) string {
	if row.Ext != "" {
		return strings.ToLower(row.Ext)
	}
	t, _, err := mime.ParseMediaType(derefString(row.ContentType))
	if err != nil || t == "application/octet-stream" {
		return ""
	}
	switch t {
	case "image/jpeg":
		return "jpg"
	case "video/mp4":
		return "mp4"
	case "audio/mpeg":
		return "mp3"
	case "text/plain":
		return "txt"
	}
	exts, _ := mime.ExtensionsByType(t)
	for _, ext := range exts {
		ext = strings.TrimPrefix(ext, ".")
		if len(ext) > 0 && len(ext) <= 16 && strings.Trim(ext, "abcdefghijklmnopqrstuvwxyz0123456789") == "" {
			return ext
		}
	}
	return ""
}

// MountStorageOrphans 在调用方事务内，将无引用的已登记对象挂到同库根目录的新文件夹，复用原存储记录。
func (r *NodeRepository) MountStorageOrphans(ctx context.Context, libraryID uint64, folderName string, buckets map[string]string) (folderID uint64, mounted, bytes, skipped int64, err error) {
	if _, ok := txctx.FromContext(ctx); !ok {
		return 0, 0, 0, 0, fmt.Errorf("%w: mounting requires a transaction", ErrInvalidState)
	}
	root, err := r.findLibraryRootNode(ctx, libraryID)
	if err != nil {
		return 0, 0, 0, 0, mapDBError(err)
	}
	rootID := toDomainUint64(root.ID)
	if err := r.LockSiblingNameScope(ctx, libraryID, rootID); err != nil {
		return 0, 0, 0, 0, err
	}
	db := r.dbWithContext(ctx)
	var after int64
	for {
		var ids []int64
		// 先锁定对象，再在新的 READ COMMITTED 快照中复核所有文件引用（包含回收站）。
		err := mountCandidates(db, libraryID).Where("id > ?", after).Order("id").
			Limit(mountPageSize).Clauses(clause.Locking{Strength: "UPDATE"}).Pluck("id", &ids).Error
		if err != nil {
			return 0, 0, 0, 0, err
		}
		if len(ids) == 0 {
			return folderID, mounted, bytes, skipped, nil
		}
		after = ids[len(ids)-1]
		rows, err := readMountPage(db, libraryID, ids)
		if err != nil {
			return 0, 0, 0, 0, err
		}
		eligible := rows[:0]
		for _, row := range rows {
			if buckets[row.Provider] == row.Bucket {
				eligible = append(eligible, row)
			}
		}
		skipped += int64(len(ids) - len(eligible))
		if len(eligible) == 0 {
			continue
		}
		if folderID == 0 {
			folder, err := r.CreateNode(ctx, CreateNodeInput{LibraryID: libraryID, ParentID: rootID, Type: domainnode.TypeDirectory, Name: folderName})
			if err != nil {
				return 0, 0, 0, 0, err
			}
			folderID = folder.ID
		}
		pageBytes, err := insertMountPage(db, libraryID, folderID, mounted, eligible)
		if err != nil {
			return 0, 0, 0, 0, err
		}
		mounted += int64(len(eligible))
		bytes += pageBytes
	}
}

// 文件夹在当前事务中新建，子节点按原对象 ID 的顺序排列，沿用普通目录的默认节点字段。
func insertMountPage(db *gorm.DB, libraryID, folderID uint64, offset int64, rows []mountObjectRow) (int64, error) {
	parent := int64(folderID)
	nodes := make([]model.Node, len(rows))
	for i, row := range rows {
		order := (offset + int64(i) + 1) * 15
		if order > int64(moveMaxInt32) {
			return 0, fmt.Errorf("%w: folder sort order exhausted", ErrInvalidState)
		}
		nodes[i] = model.Node{
			LibraryID: int64(libraryID), ParentID: &parent, NodeType: nodeTypeFile, SortOrder: int32(order),
			Name: "recovered-" + strconv.FormatInt(row.ID, 10), Ext: nullableString(mountExtension(row)),
			BuiltInType: "DEF", ViewMeta: "{}",
		}
	}
	if err := db.Create(&nodes).Error; err != nil {
		return 0, mapDBError(err)
	}
	files := make([]model.NodeFile, len(rows))
	var bytes int64
	for i, row := range rows {
		files[i] = model.NodeFile{
			FileID: nodes[i].ID, LibraryID: int64(libraryID), StorageObjectID: row.ID,
			MimeType: row.ContentType, FileSize: row.ContentLength, ChecksumSha256: row.Checksum,
		}
		bytes += row.ContentLength
	}
	return bytes, db.Create(&files).Error
}
