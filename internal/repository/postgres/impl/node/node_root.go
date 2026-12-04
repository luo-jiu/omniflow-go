package repository

import (
	"context"
	"errors"
	"time"

	pgmodel "omniflow-go/internal/repository/postgres/model"

	"gorm.io/gorm"
)

const defaultRootNodeName = "根目录"

// EnsureLibraryRootNodeID 返回资料库根节点 ID；若不存在则自动创建。
func (r *NodeRepository) EnsureLibraryRootNodeID(ctx context.Context, libraryID uint64) (uint64, error) {
	root, err := r.findLibraryRootNode(ctx, libraryID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		root = &pgmodel.Node{
			Name:        defaultRootNodeName,
			BuiltInType: "DEF",
			NodeType:    nodeTypeDirectory,
			ArchiveMode: false,
			ViewMeta:    "{}",
			SortOrder:   0,
			ParentID:    nil,
			LibraryID:   toPGInt64(libraryID),
		}
		if createErr := r.dbWithContext(ctx).Create(root).Error; createErr != nil {
			return 0, createErr
		}
	}

	rootID := toDomainUint64(root.ID)
	if repairErr := r.repairParentReferences(ctx, libraryID, rootID); repairErr != nil {
		return 0, repairErr
	}

	return rootID, nil
}

func (r *NodeRepository) findLibraryRootNode(ctx context.Context, libraryID uint64) (*pgmodel.Node, error) {
	var root pgmodel.Node
	if err := r.dbWithContext(ctx).
		Model(&pgmodel.Node{}).
		Where(
			"library_id = ? AND node_type = ? AND deleted_at IS NULL AND (parent_id IS NULL OR parent_id = 0)",
			toPGInt64(libraryID),
			nodeTypeDirectory,
		).
		Order("id ASC").
		First(&root).Error; err != nil {
		return nil, err
	}
	return &root, nil
}

// 根节点保持当前等价的 NULL / 0 引用，其他节点都需要本库的目录父节点。
// 回收站子项可以继续挂在回收站目录下；存活子项只接受存活父目录。
const invalidParentReference = `
    n.library_id = @library AND (
        (n.id = @root AND n.parent_id > 0)
        OR (n.id <> @root AND (
            n.parent_id IS NULL OR n.parent_id <= 0 OR n.parent_id = n.id
            OR NOT EXISTS (
                SELECT 1 FROM nodes AS p
                WHERE p.id = n.parent_id AND p.library_id = n.library_id AND p.node_type = @directory
                    AND (p.deleted_at IS NULL OR n.deleted_at IS NOT NULL)
            )
        ))
    )`

func (r *NodeRepository) repairParentReferences(ctx context.Context, libraryID, rootNodeID uint64) error {
	db := r.dbWithContext(ctx)
	args := map[string]any{
		"library": toPGInt64(libraryID), "root": toPGInt64(rootNodeID), "directory": nodeTypeDirectory,
	}
	// 健康库只执行读查询，避免传输整库元数据、申请写锁及触发语句级更新触发器。
	var broken bool
	if err := db.Raw("SELECT EXISTS (SELECT 1 FROM nodes AS n WHERE "+invalidParentReference+")", args).
		Scan(&broken).Error; err != nil || !broken {
		return err
	}
	// 在实际写入时重新判断父引用，避免覆盖检查后发生的合法移动。
	args["now"] = time.Now().UTC()
	return db.Exec(`UPDATE nodes AS n
        SET parent_id = CASE WHEN n.id = @root THEN NULL ELSE CAST(@root AS bigint) END, updated_at = @now
        WHERE `+invalidParentReference, args).Error
}
