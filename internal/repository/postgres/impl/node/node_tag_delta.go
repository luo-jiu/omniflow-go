package repository

import (
	"context"
	"encoding/json"
	"time"

	"gorm.io/gen/field"
	"gorm.io/gorm/clause"
	domainnode "omniflow-go/internal/domain/node"
	domaintag "omniflow-go/internal/domain/tag"
	pgmodel "omniflow-go/internal/repository/postgres/model"
)

// ReadNodeTagState 读取正式关系；调用方事务内持有节点共享锁以取得一致快照。
func (r *NodeRepository) ReadNodeTagState(ctx context.Context, nodeID, libraryID uint64, usage string) (domainnode.TagState, error) {
	q := r.query(ctx)
	n, err := q.Node.WithContext(ctx).Where(q.Node.ID.Eq(toPGInt64(nodeID)), q.Node.LibraryID.Eq(toPGInt64(libraryID))).
		Clauses(clause.Locking{Strength: "SHARE"}).First()
	if err != nil {
		return domainnode.TagState{}, mapDBError(err)
	}
	return r.nodeTagState(ctx, n, usage)
}

func (r *NodeRepository) nodeTagState(ctx context.Context, n *pgmodel.Node, usage string) (domainnode.TagState, error) {
	q := r.query(ctx)
	relations := q.NodeTagRel.WithContext(ctx).Where(q.NodeTagRel.NodeID.Eq(n.ID), q.NodeTagRel.LibraryID.Eq(n.LibraryID))
	if usage != "" {
		tags := q.Tag
		// 已绑定的停用与删除定义仍可读取，以便编辑器显式移除它们。
		ids := tags.WithContext(ctx).Unscoped().Select(tags.ID).
			Where(tags.Usage.Eq(usage), field.Or(tags.LibraryID.Eq(n.LibraryID), tags.LibraryID.IsNull()))
		relations = relations.Where(relations.Columns(q.NodeTagRel.TagID).In(ids))
	}
	rows, err := relations.Order(q.NodeTagRel.TagID).Find()
	if err != nil {
		return domainnode.TagState{}, mapDBError(err)
	}
	ids := make([]uint64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, toDomainUint64(row.TagID))
	}
	parents := []uint64{}
	if n.ParentID != nil {
		parents = append(parents, toDomainUint64(*n.ParentID))
	}
	return domainnode.TagState{NodeID: toDomainUint64(n.ID), LibraryID: toDomainUint64(n.LibraryID),
		ParentID: parentIDValue(n.ParentID), TagIDs: ids, AffectedParentIDs: parents}, nil
}

// ApplyNodeTagDelta 必须在 usecase 事务中调用，只修改明确指定的关系与相关内容标签投影。
func (r *NodeRepository) ApplyNodeTagDelta(ctx context.Context, nodeID, libraryID, ownerID uint64, add, remove []uint64) (domainnode.TagState, error) {
	q := r.query(ctx)
	n, err := q.Node.WithContext(ctx).Where(q.Node.ID.Eq(toPGInt64(nodeID)), q.Node.LibraryID.Eq(toPGInt64(libraryID))).
		Clauses(clause.Locking{Strength: "UPDATE"}).First()
	if err != nil {
		return domainnode.TagState{}, mapDBError(err)
	}
	// 锁住指定定义；库标签跟随库权限，不受创建者账号或旧资源绑定策略限制。
	requested := append(append([]uint64{}, add...), remove...)
	var tags []*pgmodel.Tag
	db := r.dbWithContext(ctx)
	legacyBound := db.Model(&pgmodel.NodeTagRel{}).Select("tag_id").Where("library_id = ?", libraryID)
	err = db.Unscoped().Where("id IN ? AND scope = ?", toPGInt64Slice(requested), "resource").
		Where("library_id = ? OR (library_id IS NULL AND (owner_user_id = ? OR owner_user_id IS NULL OR id IN (?)))", libraryID, ownerID, legacyBound).
		Order("id").Clauses(clause.Locking{Strength: "SHARE"}).Find(&tags).Error
	if err != nil {
		return domainnode.TagState{}, mapDBError(err)
	}
	if len(tags) != len(requested) {
		return domainnode.TagState{}, ErrInvalidState
	}
	addSet := make(map[uint64]bool, len(add))
	for _, id := range add {
		addSet[id] = true
	}
	hasContentChange := false
	for _, tag := range tags {
		if addSet[uint64(tag.ID)] && (tag.LibraryID == nil || *tag.LibraryID != int64(libraryID) || !tag.Enabled || tag.DeletedAt.Valid) {
			return domainnode.TagState{}, ErrInvalidState
		}
		if tag.Usage != domaintag.UsageFileLabel {
			hasContentChange = true
		}
	}
	var meta map[string]json.RawMessage
	if hasContentChange {
		if err := json.Unmarshal([]byte(n.ViewMeta), &meta); err != nil || meta == nil {
			return domainnode.TagState{}, ErrInvalidState
		}
	}
	if len(remove) > 0 {
		_, err = q.NodeTagRel.WithContext(ctx).Where(q.NodeTagRel.NodeID.Eq(n.ID), q.NodeTagRel.LibraryID.Eq(n.LibraryID),
			q.NodeTagRel.TagID.In(toPGInt64Slice(remove)...)).Delete()
		if err != nil {
			return domainnode.TagState{}, mapDBError(err)
		}
	}
	if len(add) > 0 {
		rows := make([]*pgmodel.NodeTagRel, 0, len(add))
		for _, id := range add {
			rows = append(rows, &pgmodel.NodeTagRel{NodeID: n.ID, LibraryID: n.LibraryID, TagID: toPGInt64(id)})
		}
		err = q.NodeTagRel.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "node_id"}, {Name: "tag_id"}}, DoNothing: true}).
			Create(rows...)
		if err != nil {
			return domainnode.TagState{}, mapDBError(err)
		}
	}
	state, err := r.nodeTagState(ctx, n, "")
	if err != nil {
		return domainnode.TagState{}, err
	}
	// 文件标签只存直接关系。旧查看器按照投影中的内容标签决定是否展示自由文本。
	if !hasContentChange {
		return state, nil
	}
	content, err := r.nodeTagState(ctx, n, domaintag.UsageContent)
	if err != nil {
		return domainnode.TagState{}, err
	}
	meta["tagIds"], err = json.Marshal(content.TagIDs)
	if err != nil {
		return domainnode.TagState{}, err
	}
	delete(meta, "tag")
	encoded, err := json.Marshal(meta)
	if err != nil {
		return domainnode.TagState{}, err
	}
	updated, err := r.UpdateNodeFields(ctx, nodeID, libraryID, map[string]any{"view_meta": string(encoded), "updated_at": time.Now().UTC()})
	if err == nil && !updated {
		return domainnode.TagState{}, ErrNotFound
	}
	return state, err
}
