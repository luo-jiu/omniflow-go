package repository

import (
	"context"
	"slices"
	"time"

	domainnode "omniflow-go/internal/domain/node"
	"omniflow-go/internal/thumbnail"
)

// 每层只沿第一张卡片取图。最多经过一代合集和一个普通视频单元，终点是同一条路径中的视频。
const sqlMetadataVideoArtwork = `
WITH RECURSIVE first_item AS (
 SELECT r.id AS root_id, r.id, r.library_id, r.node_type, r.archive_mode, r.view_meta, r.updated_at,
   r.archive_mode AND NOT EXISTS (
     SELECT 1 FROM nodes parent WHERE parent.library_id = r.library_id AND parent.id = r.parent_id AND parent.id <> r.id
       AND parent.deleted_at IS NULL AND parent.node_type = 0 AND parent.built_in_type = 'VIDEO' AND parent.archive_mode
   ) AS include_collections, 0 AS depth, ARRAY[r.id] AS path
 FROM nodes r
 WHERE r.library_id = ? AND r.id IN ? AND r.node_type = 0 AND r.built_in_type = 'VIDEO' AND r.deleted_at IS NULL
 UNION ALL
 SELECT p.root_id, item.id, p.library_id, item.node_type, item.archive_mode, item.view_meta, item.updated_at, false, p.depth+1, p.path || item.id
 FROM first_item p CROSS JOIN LATERAL (
   SELECT c.id, c.node_type, c.archive_mode, c.view_meta, c.updated_at FROM nodes c
   LEFT JOIN node_files f ON f.library_id = c.library_id AND f.file_id = c.id
   WHERE p.node_type = 0 AND p.depth < 3 AND c.library_id = p.library_id AND c.parent_id = p.id
     AND NOT c.id = ANY(p.path) AND c.deleted_at IS NULL
     AND (
       (c.node_type = 1 AND f.file_id IS NOT NULL AND c.name <> '' AND c.name NOT LIKE '.%'
         AND (lower(f.mime_type) LIKE 'video/%' OR lower(ltrim(c.ext, '.')) IN ?))
       OR (p.archive_mode AND c.node_type = 0 AND c.built_in_type = 'VIDEO' AND (
         (c.archive_mode AND p.include_collections)
         OR (NOT c.archive_mode AND EXISTS (
           SELECT 1 FROM nodes m JOIN node_files mf ON mf.library_id = m.library_id AND mf.file_id = m.id
           WHERE m.library_id = c.library_id AND m.parent_id = c.id AND m.node_type = 1 AND m.deleted_at IS NULL
             AND m.name <> '' AND m.name NOT LIKE '.%'
             AND (lower(mf.mime_type) LIKE 'video/%' OR lower(ltrim(m.ext, '.')) IN ?)
         ))
       ))
     )
   ORDER BY c.sort_order, c.id LIMIT 1
 ) item
)
SELECT p.root_id, p.id AS node_id, p.node_type, p.view_meta::text AS view_meta, p.updated_at, coalesce(img.id,0) AS image_id
FROM first_item p LEFT JOIN LATERAL (
 SELECT i.id FROM nodes i JOIN node_files f ON f.library_id = i.library_id AND f.file_id = i.id
 WHERE p.node_type = 0 AND i.library_id = p.library_id AND i.parent_id = p.id AND i.name <> '' AND i.name NOT LIKE '.%'
 AND ` + metadataThumbnailImage + `
 ORDER BY i.sort_order, i.id LIMIT 1
) img ON TRUE
ORDER BY p.root_id, p.depth`

type metadataVideoSource struct {
	RootID, NodeID, ImageID uint64
	NodeType                int16
	ViewMeta                string
	UpdatedAt               time.Time
}

func (r *NodeRepository) metadataVideoArtwork(ctx context.Context, libraryID uint64, ids []uint64) ([]metadataVideoSource, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var sources []metadataVideoSource
	err := r.scanRaw(ctx, &sources, sqlMetadataVideoArtwork, libraryID, toPGInt64Slice(ids), archiveVideoExtensions, archiveVideoExtensions, thumbnail.MaxSourceBytes)
	return sources, err
}

func applyMetadataVideoArtwork(entries []domainnode.MetadataEntry, sources []metadataVideoSource, pinned map[uint64]uint64, valid map[uint64]bool) {
	byID := make(map[uint64]*domainnode.MetadataEntry, len(entries))
	for i := range entries {
		entry := &entries[i]
		if entry.Type == domainnode.TypeDirectory && entry.BuiltInType == "VIDEO" && entry.Path != "" {
			// 空数组表示首项确实缺图，客户端据此区分只返回集合封面的旧接口。
			entry.PreviewCoverNodeIDs = []uint64{}
			entry.PreviewVideoNodeID = 0
			entry.PreviewVideoUpdatedAt = ""
			byID[entry.ID] = entry
		}
	}
	for _, src := range sources {
		entry := byID[src.RootID]
		if entry == nil {
			continue
		}
		explicit := pinned[src.NodeID]
		if !valid[explicit] {
			explicit = 0
		}
		for _, id := range []uint64{explicit, src.ImageID} {
			if id > 0 && !slices.Contains(entry.PreviewCoverNodeIDs, id) {
				entry.PreviewCoverNodeIDs = append(entry.PreviewCoverNodeIDs, id)
			}
		}
		if src.NodeType == nodeTypeFile {
			entry.PreviewVideoNodeID = src.NodeID
			entry.PreviewVideoUpdatedAt = src.UpdatedAt.UTC().Format(time.RFC3339Nano)
		}
	}
}
