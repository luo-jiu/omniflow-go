package repository

import (
	"context"
	"encoding/json"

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

// EnumerateMigrationRoots 枚举有效起点与各自负责的物理对象。共享对象归属最早选中的起点。
// 空目录或全在目标 provider 的起点有空列表，已回收和不属于当前库的起点不返回。
// 在嵌套选中目录处切分子树，使每个节点只访问一次，再沿起点的父子关系传递最先覆盖它的序号。
func (r *MigrationRepository) EnumerateMigrationRoots(
	ctx context.Context, libraryID int64, rootNodeIDs []int64, targetProvider string,
) (map[int64][]domain.StorageObjectRef, error) {
	const querySQL = `
		WITH RECURSIVE roots AS (
			SELECT n.id, n.parent_id, min(request.ord) AS ord
			FROM jsonb_array_elements_text(?::jsonb) WITH ORDINALITY AS request(id, ord)
			JOIN nodes n ON n.id = request.id::bigint AND n.library_id = ? AND n.deleted_at IS NULL
			GROUP BY n.id, n.parent_id
		), sub AS (
			SELECT id, ord FROM roots
			UNION ALL
			SELECT n.id, s.ord FROM nodes n JOIN sub s ON s.id = n.parent_id
			LEFT JOIN roots nested ON nested.id = n.id
			WHERE n.library_id = ? AND n.deleted_at IS NULL AND nested.id IS NULL
		), root_parents AS (
			SELECT r.ord, p.ord AS parent_ord FROM roots r LEFT JOIN sub p ON p.id = r.parent_id
		), owners AS (
			SELECT ord, ord AS first_ord FROM root_parents WHERE parent_ord IS NULL
			UNION ALL
			SELECT r.ord, least(r.ord, o.first_ord)
			FROM owners o JOIN root_parents r ON r.parent_ord = o.ord
		), assigned AS (
			SELECT nf.storage_object_id, min(o.first_ord) AS ord
			FROM sub s JOIN owners o ON o.ord = s.ord
			JOIN node_files nf ON nf.file_id = s.id AND nf.library_id = ?
			GROUP BY nf.storage_object_id
		), objects AS (
			SELECT a.ord, so.id AS storage_object_id, so.provider, so.bucket, so.object_key, so.content_length, so.content_type
			FROM assigned a JOIN storage_objects so ON so.id = a.storage_object_id
			WHERE so.library_id = ? AND so.deleted_at IS NULL AND so.provider <> ?
		)
		SELECT r.id AS root_id, obj.storage_object_id, obj.provider, obj.bucket, obj.object_key, obj.content_length, obj.content_type
		FROM roots r LEFT JOIN objects obj ON obj.ord = r.ord
		ORDER BY r.ord, obj.storage_object_id`
	roots, err := json.Marshal(rootNodeIDs)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		RootID                  int64
		domain.StorageObjectRef `gorm:"embedded"`
	}
	if err := r.dbWithContext(ctx).Raw(querySQL, string(roots), libraryID, libraryID, libraryID, libraryID,
		targetProvider).Scan(&rows).Error; err != nil {
		return nil, err
	}
	result := make(map[int64][]domain.StorageObjectRef, len(rootNodeIDs))
	for _, row := range rows {
		if row.StorageObjectID == 0 {
			result[row.RootID] = nil
			continue
		}
		result[row.RootID] = append(result[row.RootID], row.StorageObjectRef)
	}
	return result, nil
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

// CountBucketDistribution 在同一子树快照中按桶统计文件，并计算子目录数。
func (r *MigrationRepository) CountBucketDistribution(
	ctx context.Context, libraryID, rootNodeID int64,
) (*domain.BucketDistribution, error) {
	const querySQL = activeSubtreeSQL + `
        SELECT COALESCE(BTRIM(so.provider), '') AS provider, COALESCE(BTRIM(so.bucket), '') AS bucket,
            COUNT(*) FILTER (WHERE sub.node_type = 1) AS file_count,
            COUNT(*) FILTER (WHERE sub.node_type = 0 AND sub.id <> ?) AS subfolder_count,
            COALESCE(SUM(nf.file_size) FILTER (WHERE nf.file_size >= 0), 0) AS total_bytes,
            COUNT(*) FILTER (WHERE sub.node_type = 1 AND (nf.file_size IS NULL OR nf.file_size < 0)) AS unknown_size_file_count
        FROM sub
        LEFT JOIN node_files nf ON sub.node_type = 1 AND nf.file_id = sub.id AND nf.library_id = ?
        LEFT JOIN storage_objects so ON so.id = nf.storage_object_id AND so.library_id = ? AND so.deleted_at IS NULL
        GROUP BY 1, 2 ORDER BY 1, 2`
	var rows []struct {
		domain.BucketFileUsage
		SubfolderCount int64
	}
	if err := r.dbWithContext(ctx).Raw(querySQL, rootNodeID, libraryID, libraryID, rootNodeID, libraryID, libraryID).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	// 有效目录自身参与查询，保证空目录能和不存在的起点区分。仅输出包含文件的分组。
	result := &domain.BucketDistribution{ByBucket: make([]domain.BucketFileUsage, 0, len(rows))}
	for _, row := range rows {
		result.SubfolderCount += row.SubfolderCount
		if row.FileCount > 0 {
			result.ByBucket = append(result.ByBucket, row.BucketFileUsage)
		}
	}
	return result, nil
}
