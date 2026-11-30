package repository

import (
	"context"
	"slices"

	domainnode "omniflow-go/internal/domain/node"
	"omniflow-go/internal/thumbnail"
)

// 缩略图服务可解码的图片类型。
const metadataThumbnailImage = `i.node_type = 1 AND i.deleted_at IS NULL AND f.file_size <= ?
 AND (lower(ltrim(i.ext, '.')) IN ('jpg','jpeg','gif','png','webp','thumb')
      OR lower(split_part(f.mime_type, ';', 1)) IN ('image/jpeg','image/gif','image/png','image/webp'))`

// 对本页的归档批量取直属媒体单元样本，避免递归展开整棵目录树。
const sqlMetadataCoverSources = `
WITH roots AS (
 SELECT id, library_id, built_in_type, archive_mode, view_meta FROM nodes
 WHERE library_id = ? AND id IN ? AND node_type = 0 AND deleted_at IS NULL
), units AS (
 SELECT id AS root_id, id AS unit_id, library_id, built_in_type, view_meta, archive_mode, 0 AS sort_order FROM roots
 UNION ALL
 SELECT r.id, child.id, r.library_id, r.built_in_type, child.view_meta, false, child.sort_order
 FROM roots r CROSS JOIN LATERAL (
   SELECT c.id, c.view_meta, c.sort_order FROM nodes c
   WHERE r.archive_mode AND c.library_id = r.library_id AND c.parent_id = r.id
     AND c.id <> r.id AND c.deleted_at IS NULL AND c.name NOT LIKE '.%'
     AND ((c.node_type = 0 AND c.built_in_type = r.built_in_type)
       OR (c.node_type = 1 AND r.built_in_type IN ('VIDEO','AUDIO') AND c.view_meta->>'coverNodeId' IS NOT NULL
           AND ((r.built_in_type = 'VIDEO' AND lower(ltrim(c.ext, '.')) IN ?)
             OR (r.built_in_type = 'AUDIO' AND lower(ltrim(c.ext, '.')) IN ?))))
   ORDER BY c.sort_order, c.id LIMIT 12
 ) child
)
SELECT u.root_id, u.unit_id, u.built_in_type, u.view_meta::text AS view_meta, coalesce(img.id, 0) AS image_id
FROM units u LEFT JOIN LATERAL (
 SELECT i.id, i.sort_order FROM nodes i JOIN node_files f ON f.library_id = i.library_id AND f.file_id = i.id
 WHERE i.library_id = u.library_id AND i.parent_id = u.unit_id AND i.name NOT LIKE '.%'
 AND ` + metadataThumbnailImage + `
 ORDER BY i.sort_order, i.id LIMIT CASE WHEN u.root_id = u.unit_id AND (u.archive_mode OR u.built_in_type = 'GALLERY') THEN 3 ELSE 1 END
) img ON TRUE
ORDER BY u.root_id, (u.root_id <> u.unit_id), u.sort_order, u.unit_id, img.sort_order, img.id`

type metadataCoverSource struct {
	RootID, UnitID, ImageID uint64
	BuiltInType, ViewMeta   string
}

func (r *NodeRepository) attachMetadataCovers(ctx context.Context, libraryID uint64, entries []domainnode.MetadataEntry) error {
	var folders []uint64
	for _, entry := range entries {
		if entry.Type != domainnode.TypeDirectory || entry.Path == "" {
			continue
		}
		switch entry.BuiltInType {
		case "COMIC", "VIDEO", "ASMR", "AUDIO", "GALLERY":
			folders = append(folders, entry.ID)
		}
	}
	if len(folders) == 0 {
		return nil
	}
	var sources []metadataCoverSource
	if err := r.scanRaw(ctx, &sources, sqlMetadataCoverSources, libraryID, toPGInt64Slice(folders), archiveVideoExtensions, archiveAudioExtensions, thumbnail.MaxSourceBytes); err != nil {
		return err
	}
	pinned := make(map[uint64]uint64)
	explicitIDs := make(map[uint64]bool)
	for _, src := range sources {
		if _, ok := pinned[src.UnitID]; !ok {
			pinned[src.UnitID] = domainnode.ArchiveCoverNodeID(src.ViewMeta, src.BuiltInType)
			if id := pinned[src.UnitID]; id > 0 {
				explicitIDs[id] = false
			}
		}
	}
	if len(explicitIDs) > 0 {
		ids := make([]uint64, 0, len(explicitIDs))
		for id := range explicitIDs {
			ids = append(ids, id)
		}
		var valid []uint64
		const validate = `SELECT i.id FROM nodes i JOIN node_files f ON f.library_id = i.library_id AND f.file_id = i.id
			WHERE i.library_id = ? AND i.id IN ? AND ` + metadataThumbnailImage
		if err := r.scanRaw(ctx, &valid, validate, libraryID, toPGInt64Slice(ids), thumbnail.MaxSourceBytes); err != nil {
			return err
		}
		for _, id := range valid {
			explicitIDs[id] = true
		}
	}
	covers := selectMetadataCovers(sources, pinned, explicitIDs)
	for i := range entries {
		ids := covers[entries[i].ID]
		if entries[i].ArchiveMode == 0 && entries[i].BuiltInType != "GALLERY" && len(ids) > 1 {
			ids = ids[:1]
		}
		entries[i].CoverNodeIDs = ids
	}
	return nil
}

func selectMetadataCovers(sources []metadataCoverSource, pinned map[uint64]uint64, valid map[uint64]bool) map[uint64][]uint64 {
	covers := make(map[uint64][]uint64)
	add := func(root, id uint64) {
		if id > 0 && len(covers[root]) < 3 && !slices.Contains(covers[root], id) {
			covers[root] = append(covers[root], id)
		}
	}
	for _, src := range sources {
		id := pinned[src.UnitID]
		if valid[id] {
			add(src.RootID, id)
		} else if src.UnitID != src.RootID {
			add(src.RootID, src.ImageID)
		}
	}
	for _, src := range sources {
		if src.UnitID == src.RootID {
			add(src.RootID, src.ImageID)
		}
	}
	return covers
}
