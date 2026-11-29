package repository

import (
	"context"
	"sort"
	"strings"
	"time"

	domaintag "omniflow-go/internal/domain/tag"
	pgmodel "omniflow-go/internal/repository/postgres/model"
	pgquery "omniflow-go/internal/repository/postgres/query"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// LibraryTagFilter 是经 usecase 验证后的库内标签筛选条件。
type LibraryTagFilter struct {
	LibraryID   uint64
	Keyword     string
	Dimension   string
	Usage       string `json:",omitempty"`
	PresetsOnly bool   `json:",omitempty"`
	Enabled     *int
	IDs         []uint64
	NodeID      uint64
}

// LibraryTagPatch 使用指针区分省略字段与清空可选内容。
type LibraryTagPatch struct {
	Name, Dimension, Color *string
	TextColor, Description **string
	SortOrder, Enabled     *int
}

func libraryTagQuery(db *gorm.DB, filter LibraryTagFilter, after uint64, limit int, legacy bool) *gorm.DB {
	q := db.Unscoped().Model(&pgmodel.Tag{}).Where("scope = ?", "resource").Where("id > ?", after)
	if legacy {
		bound := db.Model(&pgmodel.NodeTagRel{}).Select("1").Where("library_id = ? AND tag_id = tags.id", filter.LibraryID)
		q = q.Where("library_id IS NULL AND EXISTS (?)", bound)
	} else {
		q = q.Where("library_id = ?", filter.LibraryID)
	}
	if len(filter.IDs) == 0 && filter.NodeID == 0 {
		q = q.Where("deleted_at IS NULL")
	}
	if filter.Keyword != "" {
		keyword := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(filter.Keyword)
		if legacy {
			q = q.Where("name ILIKE ?", "%"+keyword+"%")
		} else {
			q = q.Where("normalized_name ILIKE ?", "%"+keyword+"%")
		}
	}
	if filter.Dimension != "" {
		q = q.Where("dimension = ?", filter.Dimension)
	}
	if filter.Usage != "" {
		q = q.Where("usage = ?", filter.Usage)
	}
	if filter.PresetsOnly {
		q = q.Where("preset_key IS NOT NULL")
	}
	if filter.Enabled != nil {
		q = q.Where("enabled = ?", *filter.Enabled == 1)
	}
	if len(filter.IDs) > 0 {
		q = q.Where("id IN ?", filter.IDs)
	}
	if filter.NodeID > 0 {
		relations := db.Model(&pgmodel.NodeTagRel{}).Select("tag_id").Where("library_id = ? AND node_id = ?", filter.LibraryID, filter.NodeID)
		q = q.Where("id IN (?)", relations)
	}
	return q.Order("id ASC").Limit(limit)
}

// ListLibraryTags 只加载当前页；兼容定义必须已在授权库有正式关系。
func (r *TagRepository) ListLibraryTags(ctx context.Context, filter LibraryTagFilter, after uint64, limit int) ([]domaintag.Tag, error) {
	db := r.dbWithContext(ctx)
	if filter.NodeID > 0 {
		var node pgmodel.Node
		if err := db.Select("id").Where("id = ? AND library_id = ?", filter.NodeID, filter.LibraryID).First(&node).Error; err != nil {
			return nil, mapDBError(err)
		}
	}
	// 两个独立有界查询避免旧 name 兼容分支的 OR 干扰库标签名称索引。
	rows := make([]*pgmodel.Tag, 0, limit*2)
	for _, legacy := range []bool{false, true} {
		if legacy && (filter.Usage == domaintag.UsageFileLabel || filter.PresetsOnly) {
			continue
		}
		var part []*pgmodel.Tag
		if err := libraryTagQuery(db, filter, after, limit, legacy).Find(&part).Error; err != nil {
			return nil, mapDBError(err)
		}
		rows = append(rows, part...)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	if len(rows) > limit {
		rows = rows[:limit]
	}
	result := make([]domaintag.Tag, 0, len(rows))
	for _, row := range rows {
		item := libraryTagDomain(row)
		if row.LibraryID == nil {
			libraryID := filter.LibraryID
			item.LibraryID = &libraryID
			item.Legacy = true
		}
		result = append(result, item)
	}
	return result, nil
}

// CreateLibraryTag 由数据库维护 normalized_name，不再写旧资源绑定策略。
func (r *TagRepository) CreateLibraryTag(ctx context.Context, libraryID, ownerID uint64, input CreateTagInput) (domaintag.Tag, error) {
	values := map[string]any{
		"library_id": int64(libraryID), "owner_user_id": int64(ownerID), "name": input.Name,
		"type": "GENERAL", "scope": "resource", "dimension": input.Dimension,
		"color": input.Color, "text_color": input.TextColor, "sort_order": int32(input.SortOrder),
		"enabled": input.Enabled == 1, "description": input.Description,
	}
	db := r.dbWithContext(ctx).Model(&pgmodel.Tag{}).
		Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}})
	if input.Usage != "" && input.Usage != domaintag.UsageContent {
		values["usage"] = input.Usage
	}
	if input.PresetKey != nil {
		existing, err := r.findLibraryPreset(ctx, libraryID, *input.PresetKey)
		if err == nil {
			return existing, nil
		}
		if err != ErrNotFound {
			return domaintag.Tag{}, err
		}
		values["preset_key"] = *input.PresetKey
		db = db.Clauses(clause.OnConflict{
			Columns:     []clause.Column{{Name: "library_id"}, {Name: "preset_key"}},
			TargetWhere: clause.Where{Exprs: []clause.Expression{clause.Neq{Column: clause.Column{Name: "preset_key"}, Value: nil}}},
			DoNothing:   true,
		})
	}
	created := db.Create(values)
	if err := created.Error; err != nil {
		return domaintag.Tag{}, mapDBError(err)
	}
	if input.PresetKey != nil && created.RowsAffected == 0 {
		return r.findLibraryPreset(ctx, libraryID, *input.PresetKey)
	}
	id, ok := values["id"].(int64)
	if !ok || id <= 0 {
		return domaintag.Tag{}, ErrInvalidState
	}
	return r.FindLibraryTag(ctx, libraryID, uint64(id), false)
}

func (r *TagRepository) findLibraryPreset(ctx context.Context, libraryID uint64, key string) (domaintag.Tag, error) {
	q := pgquery.Use(r.dbWithContext(ctx))
	tags := q.Tag
	row, err := tags.WithContext(ctx).Where(tags.LibraryID.Eq(int64(libraryID)), tags.PresetKey.Eq(key)).First()
	if err != nil {
		return domaintag.Tag{}, mapDBError(err)
	}
	return libraryTagDomain(row), nil
}

// FindLibraryTag 按资料库边界读取定义；更新事务内可加行锁。
func (r *TagRepository) FindLibraryTag(ctx context.Context, libraryID, id uint64, lock bool) (domaintag.Tag, error) {
	var row pgmodel.Tag
	q := r.dbWithContext(ctx).Where("id = ? AND library_id = ? AND scope = ?", id, libraryID, "resource")
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := q.First(&row).Error; err != nil {
		return domaintag.Tag{}, mapDBError(err)
	}
	return libraryTagDomain(&row), nil
}

// UpdateLibraryTag 只修改 usecase 明确给出的业务字段。
func (r *TagRepository) UpdateLibraryTag(ctx context.Context, libraryID, id uint64, patch LibraryTagPatch) (domaintag.Tag, error) {
	fields := map[string]any{}
	if patch.Name != nil {
		fields["name"] = *patch.Name
	}
	if patch.Dimension != nil {
		fields["dimension"] = *patch.Dimension
	}
	if patch.Color != nil {
		fields["color"] = *patch.Color
	}
	if patch.TextColor != nil {
		fields["text_color"] = *patch.TextColor
	}
	if patch.Description != nil {
		fields["description"] = *patch.Description
	}
	if patch.SortOrder != nil {
		fields["sort_order"] = int32(*patch.SortOrder)
	}
	if patch.Enabled != nil {
		fields["enabled"] = *patch.Enabled == 1
	}
	if len(fields) > 0 {
		fields["updated_at"] = time.Now().UTC()
		result := r.dbWithContext(ctx).Model(&pgmodel.Tag{}).Where("id = ? AND library_id = ? AND scope = ?", id, libraryID, "resource").Updates(fields)
		if result.Error != nil {
			return domaintag.Tag{}, mapDBError(result.Error)
		}
		if result.RowsAffected == 0 {
			return domaintag.Tag{}, ErrNotFound
		}
	}
	return r.FindLibraryTag(ctx, libraryID, id, false)
}

// DeleteLibraryTag 软删除定义，不删除节点关系，以便查看与清理失效标签。
func (r *TagRepository) DeleteLibraryTag(ctx context.Context, libraryID, id uint64) error {
	result := r.dbWithContext(ctx).Where("id = ? AND library_id = ? AND scope = ?", id, libraryID, "resource").Delete(&pgmodel.Tag{})
	if result.Error != nil {
		return mapDBError(result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func libraryTagDomain(row *pgmodel.Tag) domaintag.Tag {
	var libraryID, ownerID *uint64
	if row.LibraryID != nil {
		value := uint64(*row.LibraryID)
		libraryID = &value
	}
	if row.OwnerUserID != nil {
		value := uint64(*row.OwnerUserID)
		ownerID = &value
	}
	created, updated := row.CreatedAt, row.UpdatedAt
	usage := row.Usage
	if usage == "" {
		usage = domaintag.UsageContent
	}
	return domaintag.Tag{ID: uint64(row.ID), LibraryID: libraryID, Deleted: row.DeletedAt.Valid,
		Name: row.Name, Type: "GENERAL", Scope: "resource", Dimension: row.Dimension, TargetKinds: []string{},
		Usage: usage, PresetKey: row.PresetKey,
		OwnerUserID: ownerID, Color: row.Color, TextColor: row.TextColor, SortOrder: int(row.SortOrder),
		Enabled: toAPIEnabled(row.Enabled), Description: row.Description, CreatedAt: &created, UpdatedAt: &updated}
}
