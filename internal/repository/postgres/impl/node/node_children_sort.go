package repository

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"

	pgmodel "omniflow-go/internal/repository/postgres/model"

	"gorm.io/gorm/clause"
)

// SortChildrenInput 的 NodeIDs 保留调用方看到的原始顺序，nil 表示全目录。
type SortChildrenInput struct {
	LibraryID, ParentID uint64
	NodeIDs             []uint64
	By                  string
	Descending          bool
}

type childOrderChange struct {
	ID    int64 `json:"id"`
	Order int32 `json:"sort_order"`
}

// SortDirectChildren 与上传、移动共用目录锁。调用方负责事务，返回选区大小和位置改变数。
func (r *NodeRepository) SortDirectChildren(ctx context.Context, input SortChildrenInput) (int, int, error) {
	// 沿用跨库移动的父节点、命名空间、移动范围锁顺序。父节点仍允许并发外键检查。
	n := r.query(ctx).Node
	parent, err := n.WithContext(ctx).Select(n.ID, n.NodeType).
		Where(n.ID.Eq(toPGInt64(input.ParentID)), n.LibraryID.Eq(toPGInt64(input.LibraryID))).
		Clauses(clause.Locking{Strength: "SHARE"}).First()
	if err != nil {
		return 0, 0, mapDBError(err)
	}
	if parent.NodeType != nodeTypeDirectory {
		return 0, 0, ErrInvalidState
	}
	if err := r.LockSiblingNameScope(ctx, input.LibraryID, input.ParentID); err != nil {
		return 0, 0, err
	}
	if err := r.lockMoveScope(ctx, input.LibraryID, input.ParentID, input.ParentID); err != nil {
		return 0, 0, err
	}

	// 和批量改名一样按 ID 顺序取锁，锁定后再按目录树的 (sort_order, id) 还原显示顺序。
	rows, err := n.WithContext(ctx).
		Select(n.ID, n.SortOrder, n.Name, n.Ext, n.NodeType, n.CreatedAt, n.UpdatedAt).
		Where(n.LibraryID.Eq(toPGInt64(input.LibraryID)), n.ParentID.Eq(toPGInt64(input.ParentID))).
		Order(n.ID.Asc()).Clauses(clause.Locking{Strength: "UPDATE"}).Find()
	if err != nil {
		return 0, 0, mapDBError(err)
	}
	slices.SortStableFunc(rows, func(a, b *pgmodel.Node) int {
		return cmp.Compare(a.SortOrder, b.SortOrder)
	})
	changes, count, changed, err := planChildSort(rows, input)
	if err != nil || len(changes) == 0 {
		return count, changed, err
	}

	// 一次批量写入只改变排序号，避免逐行更新及 ORM 自动改写文件修改时间。
	payload, err := json.Marshal(changes)
	if err != nil {
		return 0, 0, err
	}
	result := r.dbWithContext(ctx).Exec(`
		UPDATE nodes AS n SET sort_order = c.sort_order
		FROM jsonb_to_recordset(?::jsonb) AS c(id bigint, sort_order integer)
		WHERE n.library_id = ? AND n.parent_id = ? AND n.deleted_at IS NULL AND n.id = c.id`,
		string(payload), input.LibraryID, input.ParentID)
	if result.Error != nil {
		return 0, 0, mapDBError(result.Error)
	}
	if result.RowsAffected != int64(len(changes)) {
		return 0, 0, ErrConflict
	}
	return count, changed, nil
}

func planChildSort(rows []*pgmodel.Node, input SortChildrenInput) ([]childOrderChange, int, int, error) {
	start, end := 0, len(rows)
	if ids := input.NodeIDs; ids != nil {
		if len(ids) < 2 {
			return nil, 0, 0, ErrInvalidState
		}
		start = slices.IndexFunc(rows, func(row *pgmodel.Node) bool { return row.ID == toPGInt64(ids[0]) })
		end = start + len(ids)
		if start < 0 || end > len(rows) || !slices.EqualFunc(rows[start:end], ids, func(row *pgmodel.Node, id uint64) bool {
			return row.ID == toPGInt64(id)
		}) {
			return nil, 0, 0, ErrConflict
		}
	}

	ordered := slices.Clone(rows)
	slices.SortStableFunc(ordered[start:end], func(a, b *pgmodel.Node) int {
		if input.Descending {
			a, b = b, a
		}
		switch input.By {
		case "createdAt":
			return a.CreatedAt.Compare(b.CreatedAt)
		case "updatedAt":
			return a.UpdatedAt.Compare(b.UpdatedAt)
		default:
			return naturalCompare(sortableNodeName(a), sortableNodeName(b))
		}
	})
	changed := 0
	for i := start; i < end; i++ {
		if ordered[i].ID != rows[i].ID {
			changed++
		}
	}
	if changed == 0 {
		return nil, end - start, 0, nil
	}

	// 默认让每个节点接手目标位置原来的排序号，只有同号节点的 ID 次序冲突时才补间距。
	slots := make([]int32, len(rows))
	for i, row := range rows {
		slots[i] = row.SortOrder
	}
	for i := max(1, start); i <= end && i < len(rows); i++ {
		if slots[i-1] == slots[i] && ordered[i-1].ID > ordered[i].ID {
			spaceChildSortSlots(slots, start, end)
			break
		}
	}
	changes := make([]childOrderChange, 0, changed)
	for i, row := range ordered {
		if row.SortOrder != slots[i] {
			changes = append(changes, childOrderChange{ID: row.ID, Order: slots[i]})
		}
	}
	return changes, end - start, changed, nil
}

// 历史同号节点先在选区内分配整数位置。两侧无间隙时才向右借位，其他节点显示位置保持不变。
func spaceChildSortSlots(slots []int32, start, end int) {
	lower := 0
	if start > 0 {
		lower = int(slots[start-1])
	}
	for end < len(slots) && int(slots[end])-lower <= end-start {
		end++
	}
	upper := moveMaxSafeSortBase
	if end < len(slots) {
		upper = int(slots[end])
	}
	if upper-lower <= end-start {
		// 极端情况下尾部已接近 int32 上限，按当前相对位置给整层重新留出空间。
		start, end, lower, upper = 0, len(slots), 0, moveMaxInt32
	}
	step := min(moveSortStep, (upper-lower-1)/(end-start))
	for i := start; i < end; i++ {
		slots[i] = int32(lower + (i-start+1)*step)
	}
}
