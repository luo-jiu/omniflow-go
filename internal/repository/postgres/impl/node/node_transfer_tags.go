package repository

import (
	"encoding/json"
	"errors"
	"fmt"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	domaintag "omniflow-go/internal/domain/tag"
	pgmodel "omniflow-go/internal/repository/postgres/model"
)

// 同语义标签在不同资料库内拥有独立 ID。沿用原关系行能保留绑定时间及颜色顺序。
func transferNodeTags(db *gorm.DB, source, target uint64, ids []int64, nodes map[int64]pgmodel.Node) error {
	var rels []pgmodel.NodeTagRel
	if err := db.Where("node_id = ANY(?::bigint[])", transferIDArray(ids)).Order("id").Clauses(clause.Locking{Strength: "UPDATE"}).Find(&rels).Error; err != nil {
		return err
	}
	if len(rels) == 0 {
		return checkTransferTagIDs(nodes, nil)
	}
	byTag := map[int64][]int64{}
	var tagIDs []int64
	for _, rel := range rels {
		if rel.LibraryID != int64(source) {
			return fmt.Errorf("%w: 标签关系归属异常", ErrConflict)
		}
		if _, found := byTag[rel.TagID]; !found {
			tagIDs = append(tagIDs, rel.TagID)
		}
		byTag[rel.TagID] = append(byTag[rel.TagID], rel.ID)
	}
	var tags []pgmodel.Tag
	if err := db.Where("library_id = ? AND id = ANY(?::bigint[])", source, transferIDArray(tagIDs)).Order("id").Clauses(clause.Locking{Strength: "SHARE"}).Find(&tags).Error; err != nil {
		return err
	}
	if len(tags) != len(tagIDs) {
		return fmt.Errorf("%w: 节点绑定了已删除或旧账号标签，请整理后再移动", ErrConflict)
	}
	// 早期文件可能只有 view_meta.tagIds。禁止将源库的这些 ID 留给目标库解释。
	contentDefs := map[int64]bool{}
	for _, t := range tags {
		contentDefs[t.ID] = t.Usage == domaintag.UsageContent
	}
	validProjection := map[int64]map[int64]bool{}
	for _, r := range rels {
		if contentDefs[r.TagID] {
			if validProjection[r.NodeID] == nil {
				validProjection[r.NodeID] = map[int64]bool{}
			}
			validProjection[r.NodeID][r.TagID] = true
		}
	}
	if err := checkTransferTagIDs(nodes, validProjection); err != nil {
		return err
	}
	var aliases int64
	if err := db.Model(&pgmodel.TagAlias{}).Where("tag_id = ANY(?::bigint[])", transferIDArray(tagIDs)).Count(&aliases).Error; err != nil {
		return err
	}
	if aliases > 0 {
		return fmt.Errorf("%w: 标签含旧版别名，请先整理后再移动", ErrConflict)
	}
	var lib pgmodel.Library
	if err := db.Select("user_id").Where("id = ?", target).First(&lib).Error; err != nil {
		return err
	}
	content := false
	for _, tag := range tags {
		id, err := resolveTransferTag(db, tag, int64(target), lib.UserID)
		if err != nil {
			return err
		}
		if err = db.Model(&pgmodel.NodeTagRel{}).Where("id = ANY(?::bigint[])", transferIDArray(byTag[tag.ID])).Updates(map[string]any{"tag_id": id, "library_id": target}).Error; err != nil {
			return err
		}
		content = content || tag.Usage == domaintag.UsageContent
	}
	if !content {
		return nil
	}
	// 按正式关系重建迁移节点的内容标签投影，保留其他 JSON、旧文本及文件标签的原语义。
	return db.Exec(`UPDATE nodes n SET view_meta=jsonb_set(n.view_meta,'{tagIds}',p.ids)
 FROM (SELECT r.node_id,jsonb_agg(r.tag_id ORDER BY r.tag_id) AS ids FROM node_tag_rel r
 JOIN tags t ON t.id=r.tag_id WHERE r.library_id=? AND r.node_id = ANY(?::bigint[]) AND t.usage='content'
 GROUP BY r.node_id) p WHERE n.id=p.node_id AND n.library_id=?`, target, transferIDArray(ids), source).Error
}

func resolveTransferTag(db *gorm.DB, src pgmodel.Tag, target int64, owner *int64) (int64, error) {
	if !src.Enabled {
		return 0, fmt.Errorf("%w: 标签「%s」已停用，请先整理绑定", ErrConflict, src.Name)
	}
	lookup := func() (pgmodel.Tag, error) {
		q := db.Clauses(clause.Locking{Strength: "SHARE"}).Where("library_id = ?", target)
		if src.PresetKey != nil {
			q = q.Where("preset_key = ?", *src.PresetKey)
		} else {
			q = q.Where("usage = ? AND dimension = ? AND normalized_name = ? AND preset_key IS NULL", src.Usage, src.Dimension, src.NormalizedName)
		}
		var dst pgmodel.Tag
		err := q.Take(&dst).Error
		return dst, err
	}
	dst, err := lookup()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// 库级标签使用现有的定义字段；排序只属于各自的库。
		candidate := src
		candidate.ID = 0
		candidate.LibraryID = &target
		candidate.OwnerUserID = owner
		if err = db.Omit("CreatedAt", "UpdatedAt").Clauses(clause.OnConflict{DoNothing: true}).Create(&candidate).Error; err != nil {
			return 0, err
		}
		dst, err = lookup()
	}
	if err != nil {
		return 0, err
	}
	if !dst.Enabled || dst.Name != src.Name || dst.Color != src.Color || derefString(dst.TextColor) != derefString(src.TextColor) || derefString(dst.Description) != derefString(src.Description) {
		return 0, fmt.Errorf("%w: 目标仓库的「%s」标签定义不同，请统一后再移动", ErrConflict, src.Name)
	}
	return dst.ID, nil
}

func checkTransferTagIDs(nodes map[int64]pgmodel.Node, valid map[int64]map[int64]bool) error {
	for _, n := range nodes {
		var meta struct {
			TagIDs []int64 `json:"tagIds"`
		}
		if err := json.Unmarshal([]byte(n.ViewMeta), &meta); err != nil {
			return fmt.Errorf("%w: 节点的标签投影格式异常，请先整理", ErrConflict)
		}
		for _, id := range meta.TagIDs {
			if !valid[n.ID][id] {
				return fmt.Errorf("%w: 「%s」含未登记的历史标签，请先整理后再移动", ErrConflict, n.Name)
			}
		}
	}
	return nil
}
