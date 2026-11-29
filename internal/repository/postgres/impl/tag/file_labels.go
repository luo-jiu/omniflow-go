package repository

import (
	"context"

	domaintag "omniflow-go/internal/domain/tag"
	pgquery "omniflow-go/internal/repository/postgres/query"
)

// ListFileLabelBadges 按最近绑定顺序批量读取可见节点的标签，允许回显停用标签。
func (r *TagRepository) ListFileLabelBadges(ctx context.Context, libraryID uint64, nodeIDs []uint64) ([]domaintag.NodeFileLabels, error) {
	q := pgquery.Use(r.dbWithContext(ctx))
	relations, tags, nodes := q.NodeTagRel, q.Tag, q.Node
	ids := make([]int64, len(nodeIDs))
	for i, id := range nodeIDs {
		ids[i] = int64(id)
	}
	var rows []struct {
		NodeID    uint64
		ID        uint64
		Name      string
		Color     string
		Enabled   bool
		PresetKey *string
	}
	err := relations.WithContext(ctx).
		Select(relations.NodeID, tags.ID, tags.Name, tags.Color, tags.Enabled, tags.PresetKey).
		Join(tags, tags.ID.EqCol(relations.TagID), tags.LibraryID.EqCol(relations.LibraryID)).
		Join(nodes, nodes.ID.EqCol(relations.NodeID), nodes.LibraryID.EqCol(relations.LibraryID)).
		Where(relations.LibraryID.Eq(int64(libraryID)), relations.NodeID.In(ids...),
			tags.Usage.Eq(domaintag.UsageFileLabel), tags.DeletedAt.IsNull(), nodes.DeletedAt.IsNull()).
		Order(relations.NodeID, relations.CreatedAt.Desc(), relations.ID.Desc()).
		Scan(&rows)
	if err != nil {
		return nil, mapDBError(err)
	}
	entries := make([]domaintag.NodeFileLabels, 0, len(nodeIDs))
	for _, row := range rows {
		if len(entries) == 0 || entries[len(entries)-1].NodeID != row.NodeID {
			entries = append(entries, domaintag.NodeFileLabels{NodeID: row.NodeID})
		}
		entry := &entries[len(entries)-1]
		entry.Tags = append(entry.Tags, domaintag.FileLabelBadge{
			ID: row.ID, Name: row.Name, Color: row.Color, PresetKey: row.PresetKey, Enabled: toAPIEnabled(row.Enabled),
		})
	}
	return entries, nil
}
