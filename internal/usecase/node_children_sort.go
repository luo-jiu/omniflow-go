package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/repository"
)

// SortChildrenCommand 只重排一层。NodeIDs 为 nil 表示全部，否则须按目录现有顺序列出连续选区。
type SortChildrenCommand struct {
	Actor               actor.Actor
	LibraryID, ParentID uint64
	NodeIDs             []uint64
	By, Direction       string
	DryRun              bool
}

// SortChildrenResult 统计选区大小及显示位置发生变化的节点数。
type SortChildrenResult struct {
	LibraryID    uint64 `json:"libraryId"`
	ParentID     uint64 `json:"parentId"`
	SortedCount  int    `json:"sortedCount"`
	ChangedCount int    `json:"changedCount"`
}

func validateSortChildren(cmd SortChildrenCommand) error {
	if cmd.ParentID == 0 || cmd.LibraryID == 0 || cmd.ParentID > math.MaxInt64 || cmd.LibraryID > math.MaxInt64 {
		return fmt.Errorf("%w: valid parent and library ids are required", ErrInvalidArgument)
	}
	if cmd.By != "name" && cmd.By != "createdAt" && cmd.By != "updatedAt" {
		return fmt.Errorf("%w: invalid sort field", ErrInvalidArgument)
	}
	if cmd.Direction != "asc" && cmd.Direction != "desc" {
		return fmt.Errorf("%w: invalid sort direction", ErrInvalidArgument)
	}
	if cmd.NodeIDs != nil && len(cmd.NodeIDs) < 2 {
		return fmt.Errorf("%w: nodeIds requires at least two ids", ErrInvalidArgument)
	}
	seen := make(map[uint64]bool, len(cmd.NodeIDs))
	for _, id := range cmd.NodeIDs {
		if id == 0 || id > math.MaxInt64 || seen[id] {
			return fmt.Errorf("%w: node ids must be unique and positive", ErrInvalidArgument)
		}
		seen[id] = true
	}
	return nil
}

// SortChildren 在同一事务核对选区并一次性调整顺序，预演执行相同操作后回滚。
func (u *NodeUseCase) SortChildren(ctx context.Context, cmd SortChildrenCommand) (SortChildrenResult, error) {
	if err := validateSortChildren(cmd); err != nil {
		return SortChildrenResult{}, err
	}
	if err := u.ensureNodesConfigured(); err != nil {
		return SortChildrenResult{}, err
	}
	if u.tx == nil {
		return SortChildrenResult{}, fmt.Errorf("sorting children requires transaction manager")
	}
	if err := u.AuthorizeMutation(ctx, cmd.Actor, cmd.LibraryID); err != nil {
		return SortChildrenResult{}, err
	}
	result := SortChildrenResult{LibraryID: cmd.LibraryID, ParentID: cmd.ParentID}
	err := u.withinMutationTx(ctx, cmd.DryRun, func(txCtx context.Context) error {
		var err error
		result.SortedCount, result.ChangedCount, err = u.nodes.SortDirectChildren(txCtx, repository.SortChildrenInput{
			LibraryID: cmd.LibraryID, ParentID: cmd.ParentID, NodeIDs: cmd.NodeIDs, By: cmd.By, Descending: cmd.Direction == "desc",
		})
		return err
	})
	switch {
	case errors.Is(err, repository.ErrNotFound):
		return SortChildrenResult{}, ErrNotFound
	case errors.Is(err, repository.ErrInvalidState):
		return SortChildrenResult{}, fmt.Errorf("%w: parent must be a directory", ErrInvalidArgument)
	case errors.Is(err, repository.ErrConflict):
		return SortChildrenResult{}, fmt.Errorf("%w: selection does not match current sibling order", ErrConflict)
	case err != nil:
		return SortChildrenResult{}, err
	}

	mode := resolveMutationMode(cmd.DryRun)
	slog.InfoContext(ctx, "node.children.sorted", "library_id", cmd.LibraryID, "parent_id", cmd.ParentID,
		"sorted_count", result.SortedCount, "changed_count", result.ChangedCount, "mode", mode)
	_ = u.writeAudit(ctx, cmd.Actor, "node.children.sort", true, map[string]any{
		"library_id": cmd.LibraryID, "parent_id": cmd.ParentID, "by": cmd.By, "direction": cmd.Direction,
		"selection": cmd.NodeIDs != nil, "sorted_count": result.SortedCount, "changed_count": result.ChangedCount,
		"mode": mode, "dry_run": cmd.DryRun,
	})
	return result, nil
}
