package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	pgmodel "omniflow-go/internal/repository/postgres/model"
)

// 单个 bigint[] 绑定参数可覆盖大型归档，避免每个 ID 占用一个 PostgreSQL 协议参数。
func transferIDArray[T ~int64 | ~uint64](ids []T) string {
	var a strings.Builder
	a.WriteByte('{')
	for i, id := range ids {
		if i > 0 {
			a.WriteByte(',')
		}
		a.WriteString(strconv.FormatUint(uint64(id), 10))
	}
	a.WriteByte('}')
	return a.String()
}

// TransferredSubtrees 保留原节点 ID，供两端刷新目录和移除已迁出的预览。
type TransferredSubtrees struct{ Roots, Nodes, Parents []uint64 }

// TransferSubtrees 在持有两个资料库锁的事务中转移完整子树，文件字节保持在原存储。
func (r *NodeRepository) TransferSubtrees(ctx context.Context, dest MoveNodeInput, source uint64, requested []uint64, names map[uint64]string) (TransferredSubtrees, error) {
	var result TransferredSubtrees
	db := r.dbWithContext(ctx)
	parent, err := r.LockNodeForUpdate(ctx, dest.NewParentID, dest.LibraryID)
	if err != nil {
		return result, err
	}
	if parent.Type != "dir" {
		return result, fmt.Errorf("%w: 目标必须是文件夹", ErrInvalidState)
	}
	if err = r.LockSiblingNameScope(ctx, dest.LibraryID, dest.NewParentID); err != nil {
		return result, err
	}
	if err = r.lockMoveScope(ctx, dest.LibraryID, dest.NewParentID, dest.NewParentID); err != nil {
		return result, err
	}
	nodes, ids, err := r.lockTransferTree(ctx, source, requested)
	if err != nil {
		return result, err
	}
	if _, inside := nodes[int64(dest.BeforeNodeID)]; inside {
		return result, fmt.Errorf("%w: 排序参照必须属于目标目录", ErrInvalidState)
	}
	if err = checkTransferReferences(db, source, nodes, ids); err != nil {
		return result, err
	}
	if err = transferFileBindings(db, source, dest.LibraryID, ids); err != nil {
		return result, err
	}
	if err = transferNodeTags(db, source, dest.LibraryID, ids, nodes); err != nil {
		return result, err
	}
	roots := make(map[int64]bool)
	parents := map[uint64]bool{dest.NewParentID: true}
	for _, id := range requested {
		n := nodes[int64(id)]
		if n.ParentID == nil || *n.ParentID == 0 {
			return result, fmt.Errorf("%w: 不能移动仓库根目录", ErrInvalidState)
		}
		if _, nested := nodes[*n.ParentID]; nested {
			continue
		}
		roots[n.ID] = true
		result.Roots = append(result.Roots, id)
		parents[uint64(*n.ParentID)] = true
		name := names[id]
		if name == "" {
			name = n.Name
		}
		duplicate, err := r.hasDuplicateVisibleName(ctx, name, derefString(n.Ext), domainTypeCode(n.NodeType), dest.NewParentID, dest.LibraryID, 0)
		if err != nil {
			return result, err
		}
		if duplicate {
			return result, ErrConflict
		}
		order, err := r.resolveMoveSortOrder(ctx, dest)
		if err != nil {
			return result, err
		}
		moved := db.Model(&pgmodel.Node{}).Where("library_id = ? AND id = ?", source, id).Updates(map[string]any{"library_id": dest.LibraryID, "parent_id": dest.NewParentID, "name": name, "sort_order": order})
		if moved.Error != nil {
			return result, mapDBError(moved.Error)
		}
		if moved.RowsAffected != 1 {
			return result, ErrNotFound
		}
	}
	var descendants []int64
	for _, id := range ids {
		if !roots[id] {
			descendants = append(descendants, id)
		}
		result.Nodes = append(result.Nodes, uint64(id))
	}
	if len(descendants) > 0 {
		moved := db.Model(&pgmodel.Node{}).Where("library_id = ? AND id = ANY(?::bigint[])", source, transferIDArray(descendants)).Update("library_id", dest.LibraryID)
		if moved.Error != nil {
			return result, mapDBError(moved.Error)
		}
		if moved.RowsAffected != int64(len(descendants)) {
			return result, ErrNotFound
		}
	}
	if err = db.Model(&pgmodel.NodeResourceTarget{}).Where("library_id = ? AND node_id = ANY(?::bigint[])", source, transferIDArray(ids)).Update("library_id", dest.LibraryID).Error; err != nil {
		return result, err
	}
	// 同时执行节点、父级、文件和存储的延迟约束，使 dry-run 也验证最终状态。
	if err = db.Exec("SET CONSTRAINTS ALL IMMEDIATE").Error; err != nil {
		return result, err
	}
	for id := range parents {
		result.Parents = append(result.Parents, id)
	}
	sort.Slice(result.Parents, func(i, j int) bool { return result.Parents[i] < result.Parents[j] })
	return result, nil
}

// 按层锁定当前节点和子目录命名、移动空间。普通创建、拖动共用这些事务锁。
func (r *NodeRepository) lockTransferTree(ctx context.Context, library uint64, requested []uint64) (map[int64]pgmodel.Node, []int64, error) {
	db := r.dbWithContext(ctx)
	read := func() *gorm.DB {
		return db.Unscoped().Select("id", "parent_id", "node_type", "name", "ext", "view_meta", "deleted_at").Clauses(clause.Locking{Strength: "UPDATE"}).Where("library_id = ?", library).Order("id")
	}
	var rows []pgmodel.Node
	if err := read().Where("id = ANY(?::bigint[])", transferIDArray(requested)).Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	if len(rows) != len(requested) {
		return nil, nil, ErrNotFound
	}
	selected := map[int64]pgmodel.Node{}
	var ids []int64
	for len(rows) > 0 {
		var folders []int64
		var locks []string
		for _, row := range rows {
			if row.DeletedAt.Valid {
				return nil, nil, fmt.Errorf("%w: 目录含回收站项目，请先恢复或清理后再移动", ErrConflict)
			}
			if row.ParentID == nil {
				return nil, nil, fmt.Errorf("%w: 不能移动仓库根目录", ErrInvalidState)
			}
			if _, seen := selected[row.ID]; seen {
				continue
			}
			selected[row.ID] = row
			ids = append(ids, row.ID)
			if row.NodeType == nodeTypeDirectory {
				folders = append(folders, row.ID)
				locks = append(locks, fmt.Sprintf("nodes:name:%d:%d", library, row.ID), fmt.Sprintf("nodes:move:children:%d:%d", library, row.ID), fmt.Sprintf("nodes:move:parent:%d:%d", library, row.ID))
			}
		}
		if len(folders) == 0 {
			break
		}
		keys, _ := json.Marshal(locks)
		if err := db.Exec("SELECT pg_advisory_xact_lock(hashtextextended(k, 0)) FROM json_array_elements_text(?::json) AS keys(k) ORDER BY k", string(keys)).Error; err != nil {
			return nil, nil, err
		}
		rows = nil
		if err := read().Where("parent_id = ANY(?::bigint[])", transferIDArray(folders)).Find(&rows).Error; err != nil {
			return nil, nil, err
		}
	}
	return selected, ids, nil
}
