package repository

import (
	"context"

	domain "omniflow-go/internal/domain/migration"
)

// 子树只沿同库的有效节点展开，包含查询起点。
const activeSubtreeSQL = `
    WITH RECURSIVE sub AS (
        SELECT id, node_type FROM nodes
        WHERE id = ? AND library_id = ? AND deleted_at IS NULL
        UNION ALL
        SELECT n.id, n.node_type FROM nodes n
        JOIN sub s ON n.parent_id = s.id
        WHERE n.library_id = ? AND n.deleted_at IS NULL
    )`

// EnumerateStorageObjectsUnderNode 枚举给定 root_node 子树（含自身）下所有 file 类型节点
// 引用的 distinct storage_object，过滤掉已经位于目标 provider 上的对象。
//
// 返回的列表用于入队迁移子项，调用方再据此生成 target_key、计算 total_bytes。
//
// 实现使用递归 CTE（与 node_sql.go 同套范式）走 nodes → node_files → storage_objects 三表 join，
// 集中收口在仓储层。属于 AGENTS.md 数据访问规范允许的递归 / 复杂聚合豁免。
func (r *MigrationRepository) EnumerateStorageObjectsUnderNode(
	ctx context.Context,
	libraryID, rootNodeID int64,
	excludeProvider string,
) ([]domain.StorageObjectRef, error) {
	const querySQL = activeSubtreeSQL + `
		SELECT DISTINCT
			so.id            AS storage_object_id,
			so.provider      AS provider,
			so.bucket        AS bucket,
			so.object_key    AS object_key,
			so.content_length AS content_length,
			COALESCE(so.content_type, '') AS content_type
		FROM sub
		JOIN node_files nf ON nf.file_id = sub.id AND nf.library_id = ?
		JOIN storage_objects so
		     ON so.id = nf.storage_object_id
		    AND so.library_id = ?
		    AND so.deleted_at IS NULL
		WHERE so.provider <> ?
	`
	type row struct {
		StorageObjectID int64
		Provider        string
		Bucket          string
		ObjectKey       string
		ContentLength   int64
		ContentType     string
	}
	var rows []row
	if err := r.dbWithContext(ctx).
		Raw(querySQL,
			rootNodeID, libraryID,
			libraryID,
			libraryID,
			libraryID,
			excludeProvider,
		).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]domain.StorageObjectRef, 0, len(rows))
	for _, r := range rows {
		out = append(out, domain.StorageObjectRef{
			StorageObjectID: r.StorageObjectID,
			Provider:        r.Provider,
			Bucket:          r.Bucket,
			ObjectKey:       r.ObjectKey,
			ContentLength:   r.ContentLength,
			ContentType:     r.ContentType,
		})
	}
	return out, nil
}

// CountStorageDistribution 给迁移 dialog 用，
// 返回 root_node 子树下按 provider 聚合的 (file_count, total_bytes)。
func (r *MigrationRepository) CountStorageDistribution(
	ctx context.Context,
	libraryID, rootNodeID int64,
) ([]ProviderDistribution, error) {
	const querySQL = activeSubtreeSQL + `
        , objects AS (
            SELECT DISTINCT so.id, so.provider, so.content_length
            FROM sub
            JOIN node_files nf ON nf.file_id = sub.id AND nf.library_id = ?
            JOIN storage_objects so ON so.id = nf.storage_object_id
                AND so.library_id = ? AND so.deleted_at IS NULL
            WHERE sub.node_type = 1
        )
        SELECT provider, COUNT(*) AS file_count, SUM(content_length) AS total_bytes
        FROM objects GROUP BY provider ORDER BY provider
	`
	var rows []ProviderDistribution
	if err := r.dbWithContext(ctx).
		Raw(querySQL, rootNodeID, libraryID, libraryID, libraryID, libraryID).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// ProviderDistribution 表示某 provider 下的对象分布。
type ProviderDistribution struct {
	Provider   string `json:"provider"`
	FileCount  int64  `json:"file_count"`
	TotalBytes int64  `json:"total_bytes"`
}

// CountBucketDistribution 按实际记录的 provider、bucket 统计每个逻辑文件及其已知大小。
func (r *MigrationRepository) CountBucketDistribution(ctx context.Context, libraryID, rootNodeID int64) ([]domain.BucketFileUsage, error) {
	const querySQL = activeSubtreeSQL + `
        SELECT COALESCE(BTRIM(so.provider), '') AS provider, COALESCE(BTRIM(so.bucket), '') AS bucket,
            COUNT(*) FILTER (WHERE sub.node_type = 1) AS file_count,
            COALESCE(SUM(nf.file_size) FILTER (WHERE nf.file_size >= 0), 0) AS total_bytes,
            COUNT(*) FILTER (WHERE sub.node_type = 1 AND (nf.file_size IS NULL OR nf.file_size < 0)) AS unknown_size_file_count
        FROM sub
        LEFT JOIN node_files nf ON sub.node_type = 1 AND nf.file_id = sub.id AND nf.library_id = ?
        LEFT JOIN storage_objects so ON so.id = nf.storage_object_id AND so.library_id = ? AND so.deleted_at IS NULL
        GROUP BY 1, 2 ORDER BY 1, 2`
	var rows []domain.BucketFileUsage
	if err := r.dbWithContext(ctx).Raw(querySQL, rootNodeID, libraryID, libraryID, libraryID, libraryID).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	// 有效目录自身参与查询，保证空目录能和不存在的起点区分。仅输出包含文件的分组。
	files := rows[:0]
	for _, row := range rows {
		if row.FileCount > 0 {
			files = append(files, row)
		}
	}
	return files, nil
}
