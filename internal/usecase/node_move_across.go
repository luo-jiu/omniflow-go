package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"omniflow-go/internal/repository"
)

const CrossLibraryMoveTimeout = 2 * time.Minute

// 跨库移动只转移元数据及原对象的归属。受保护的源库与目标库都必须允许写入。
func (u *NodeUseCase) moveAcrossLibraries(ctx context.Context, cmd MoveNodeBatchCommand, items []MoveNodeBatchItemCommand) (MoveNodeBatchResult, error) {
	if u.tx == nil {
		return MoveNodeBatchResult{}, fmt.Errorf("cross-library move requires a transaction manager")
	}
	if err := u.AuthorizeMutation(ctx, cmd.Actor, cmd.TargetLibraryID); err != nil {
		return MoveNodeBatchResult{}, err
	}
	names := make(map[uint64]string, len(items))
	ids := make([]uint64, 0, len(items))
	for _, item := range items {
		if utf8.RuneCountInString(item.Name) > 255 || strings.ContainsAny(item.Name, "/\x00") {
			return MoveNodeBatchResult{}, fmt.Errorf("%w: invalid node name", ErrInvalidArgument)
		}
		ids = append(ids, item.NodeID)
		names[item.NodeID] = item.Name
	}
	ctx, cancel := context.WithTimeout(ctx, CrossLibraryMoveTimeout)
	defer cancel()
	var result MoveNodeBatchResult
	readyToCommit := false
	err := u.withinMutationTx(ctx, cmd.DryRun, func(tx context.Context) error {
		if err := u.nodes.LockLibrariesForMove(tx, cmd.LibraryID, cmd.TargetLibraryID); err != nil {
			return err
		}
		for _, id := range []uint64{cmd.LibraryID, cmd.TargetLibraryID} {
			if err := u.AuthorizeMutation(tx, cmd.Actor, id); err != nil {
				return err
			}
		}
		moved, err := u.nodes.TransferSubtrees(tx, repository.MoveNodeInput{LibraryID: cmd.TargetLibraryID, NewParentID: cmd.NewParentID, BeforeNodeID: cmd.BeforeNodeID, UpdatedAt: time.Now().UTC()}, cmd.LibraryID, ids, names)
		if err == nil {
			readyToCommit = true
			result = MoveNodeBatchResult{MovedNodeIDs: moved.Roots, MovedCount: len(moved.Roots), AffectedParentIDs: moved.Parents, TransferredNodeIDs: moved.Nodes}
		}
		return err
	})
	if err != nil {
		if readyToCommit && !cmd.DryRun {
			return MoveNodeBatchResult{}, fmt.Errorf("移动提交结果待核对，请按原节点 ID 检查两个仓库后再重试: %w", err)
		}
		switch {
		case errors.Is(err, repository.ErrNotFound):
			return MoveNodeBatchResult{}, ErrNotFound
		case err == repository.ErrConflict:
			return MoveNodeBatchResult{}, errNodeNameAlreadyExists
		case errors.Is(err, repository.ErrConflict):
			return MoveNodeBatchResult{}, newClientMessageError(ErrConflict, strings.TrimPrefix(err.Error(), repository.ErrConflict.Error()+": "))
		case errors.Is(err, repository.ErrInvalidState):
			return MoveNodeBatchResult{}, newClientMessageError(ErrInvalidArgument, strings.TrimPrefix(err.Error(), repository.ErrInvalidState.Error()+": "))
		default:
			return MoveNodeBatchResult{}, err
		}
	}
	_ = u.writeAudit(ctx, cmd.Actor, "node.move.batch", true, map[string]any{"library_id": cmd.LibraryID, "target_library_id": cmd.TargetLibraryID, "new_parent_id": cmd.NewParentID, "moved_node_ids": result.MovedNodeIDs, "transferred_count": len(result.TransferredNodeIDs), "dry_run": cmd.DryRun, "mode": resolveMutationMode(cmd.DryRun)})
	slog.InfoContext(ctx, "node.move.cross_library", "library_id", cmd.LibraryID, "target_library_id", cmd.TargetLibraryID, "transferred_count", len(result.TransferredNodeIDs), "dry_run", cmd.DryRun)
	return result, nil
}
