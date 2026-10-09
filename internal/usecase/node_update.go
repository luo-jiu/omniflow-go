package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	domainnode "omniflow-go/internal/domain/node"
	"omniflow-go/internal/repository"
)

// Update 在节点行锁内校验最终配置与可选版本条件，dry-run 运行相同更新后回滚。
func (u *NodeUseCase) Update(ctx context.Context, nodeID uint64, cmd UpdateNodeCommand) error {
	if err := u.ensureNodesConfigured(); err != nil {
		return err
	}
	if nodeID == 0 || nodeID > math.MaxInt64 || cmd.LibraryID > math.MaxInt64 {
		return fmt.Errorf("%w: valid node id and library id are required", ErrInvalidArgument)
	}
	var expectedTime *time.Time
	if cmd.ExpectedUpdatedAt != nil {
		parsed, err := time.Parse(time.RFC3339Nano, *cmd.ExpectedUpdatedAt)
		if err != nil || parsed.IsZero() {
			return fmt.Errorf("%w: expectedUpdatedAt must be an RFC3339 timestamp", ErrInvalidArgument)
		}
		expectedTime = &parsed
	}
	if u.tx == nil {
		return fmt.Errorf("node update requires transaction manager")
	}
	libraryID := cmd.LibraryID
	if libraryID == 0 {
		node, err := u.GetNodeDetail(ctx, cmd.Actor, nodeID)
		if err != nil {
			return err
		}
		libraryID = node.LibraryID
	} else if err := u.AuthorizeRead(ctx, cmd.Actor, libraryID); err != nil {
		return err
	}
	if err := u.AuthorizeMutation(ctx, cmd.Actor, libraryID); err != nil {
		return err
	}

	var node domainnode.Node
	var nextViewMeta, nextBuiltInType string
	changed := false
	err := u.withinMutationTx(ctx, cmd.DryRun, func(txCtx context.Context) error {
		var err error
		node, err = u.nodes.LockNodeForUpdate(txCtx, nodeID, libraryID)
		if err != nil {
			return err
		}
		if expectedTime != nil && !node.UpdatedAt.Equal(*expectedTime) {
			return fmt.Errorf("%w: node changed; read its current metadata before retrying", ErrConflict)
		}
		if cmd.RequireDirectory && node.Type != domainnode.TypeDirectory {
			return fmt.Errorf("%w: target node must be a directory", ErrInvalidArgument)
		}
		updates, err := prepareNodeUpdateFields(node, cmd)
		if err != nil || len(updates) == 0 {
			return err
		}
		nextViewMeta, nextBuiltInType = node.ViewMeta, node.BuiltInType
		if value, ok := updates["view_meta"].(string); ok {
			nextViewMeta = value
		}
		if value, ok := updates["built_in_type"].(string); ok {
			nextBuiltInType = value
		}
		updates["updated_at"] = time.Now().UTC()
		changed, err = u.nodes.UpdateNodeFields(txCtx, nodeID, libraryID, updates)
		if err != nil {
			return err
		}
		if !changed {
			return repository.ErrNotFound
		}
		return nil
	})
	if err != nil {
		slog.WarnContext(ctx, "node.update_failed", "node_id", nodeID, "library_id", libraryID,
			"mode", resolveMutationMode(cmd.DryRun), "error", err)
		if errors.Is(err, repository.ErrNotFound) {
			return ErrNotFound
		}
		if errors.Is(err, repository.ErrInvalidState) {
			return fmt.Errorf("%w: invalid node update request", ErrInvalidArgument)
		}
		return err
	}
	if !changed {
		return nil
	}
	if !cmd.DryRun && node.Type == domainnode.TypeDirectory && cmd.BuiltInType != nil {
		if normalized := normalizeArchiveCardBuiltInType(nextBuiltInType); normalized != "" {
			_ = u.warmupArchiveCoverMetaForNodes(ctx, libraryID, normalized, []ArchiveCardItem{{
				ID: node.ID, ViewMeta: nextViewMeta,
			}})
		}
	}
	_ = u.writeAudit(ctx, cmd.Actor, "node.update", true, map[string]any{
		"node_id": nodeID, "library_id": libraryID, "mode": resolveMutationMode(cmd.DryRun), "dry_run": cmd.DryRun,
	})
	slog.InfoContext(ctx, "node.updated", "node_id", nodeID, "library_id", libraryID,
		"has_built_in_type", cmd.BuiltInType != nil, "has_archive_mode", cmd.ArchiveMode != nil,
		"has_view_meta", cmd.ViewMeta != nil, "mode", resolveMutationMode(cmd.DryRun), "dry_run", cmd.DryRun)
	return nil
}

func prepareNodeUpdateFields(node domainnode.Node, cmd UpdateNodeCommand) (map[string]any, error) {
	updates := map[string]any{}
	builtInType := strings.ToUpper(strings.TrimSpace(node.BuiltInType))
	if builtInType == "" {
		builtInType = "DEF"
	}
	archiveMode := node.ArchiveMode
	if cmd.BuiltInType != nil {
		if value := strings.ToUpper(strings.TrimSpace(*cmd.BuiltInType)); value != "" {
			builtInType = value
		}
		updates["built_in_type"] = builtInType
		if builtInType == "DEF" {
			archiveMode = 0
			updates["archive_mode"] = false
		}
	}
	if cmd.ArchiveMode != nil {
		archiveMode = *cmd.ArchiveMode
		updates["archive_mode"] = archiveMode == 1
	}
	if cmd.BuiltInType != nil || cmd.ArchiveMode != nil {
		switch builtInType {
		case "DEF", "COMIC", "ASMR", "VIDEO", "AUDIO", "GALLERY":
		default:
			return nil, fmt.Errorf("%w: unsupported built-in type", ErrInvalidArgument)
		}
		if archiveMode != 0 && archiveMode != 1 {
			return nil, fmt.Errorf("%w: archive mode only supports 0 or 1", ErrInvalidArgument)
		}
		if archiveMode == 1 && (builtInType == "DEF" || node.Type != domainnode.TypeDirectory) {
			return nil, fmt.Errorf("%w: archive mode requires a non-DEF directory", ErrInvalidArgument)
		}
		if node.Type != domainnode.TypeDirectory &&
			(builtInType == "AUDIO" || builtInType == "VIDEO" || builtInType == "GALLERY") {
			return nil, fmt.Errorf("%w: %s built-in type only supports directories", ErrInvalidArgument, builtInType)
		}
	}
	if cmd.ViewMeta != nil {
		viewMeta := strings.TrimSpace(*cmd.ViewMeta)
		if viewMeta == "" {
			viewMeta = "{}"
		}
		// 标签只能通过关系增量接口修改。旧 viewer 的快照不得覆盖行锁内的现有投影。
		var next, current map[string]json.RawMessage
		if json.Unmarshal([]byte(viewMeta), &next) != nil || next == nil {
			return nil, fmt.Errorf("%w: viewMeta must be a JSON object", ErrInvalidArgument)
		}
		if strings.TrimSpace(node.ViewMeta) != "" && json.Unmarshal([]byte(node.ViewMeta), &current) != nil {
			return nil, fmt.Errorf("%w: current node metadata is invalid", ErrInvalidArgument)
		}
		delete(next, "tagIds")
		if ids, ok := current["tagIds"]; ok {
			next["tagIds"] = ids
		}
		// 旧文本只读兼容；增量编辑清除后，陈旧 viewer 保存不能将它复活。
		delete(next, "tag")
		if legacy, ok := current["tag"]; ok {
			next["tag"] = legacy
		}
		encoded, err := json.Marshal(next)
		if err != nil {
			return nil, err
		}
		updates["view_meta"] = string(encoded)
	}
	return updates, nil
}
