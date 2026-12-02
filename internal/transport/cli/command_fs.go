package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	domainnode "omniflow-go/internal/domain/node"
)

func (a *App) runFSMkdir(args []string) error {
	fs := a.newFlagSet("fs mkdir")

	var (
		baseURL        string
		libraryID      uint64
		parentID       uint64
		parentPath     string
		name           string
		conflictPolicy string
		dryRun         bool
		jsonOut        bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&libraryID, "library-id", 0, "library id (required)")
	fs.Uint64Var(&parentID, "parent-id", 0, "parent node id (optional, default root)")
	fs.StringVar(&parentPath, "parent-path", "", "parent path from root, e.g. /docs")
	fs.StringVar(&name, "name", "", "directory name (required)")
	fs.StringVar(&conflictPolicy, "conflict-policy", "", "name conflict strategy: error or auto_rename")
	fs.BoolVar(&dryRun, "dry-run", false, "preview only, do not commit changes")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if libraryID == 0 {
		return errors.New("`--library-id` is required")
	}

	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("`--name` is required")
	}
	conflictPolicy = strings.TrimSpace(conflictPolicy)

	parentPath = strings.TrimSpace(parentPath)
	if parentID > 0 && parentPath != "" {
		return errors.New("`--parent-id` and `--parent-path` cannot be used together")
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	if parentPath != "" {
		_, parentNode, err := resolveNodeByPath(context.Background(), client, libraryID, parentPath)
		if err != nil {
			return err
		}
		if parentNode.Type != "dir" {
			return fmt.Errorf("`--parent-path` must resolve to a directory, got type=%s", parentNode.Type)
		}
		parentID = parentNode.ID
	}

	created, err := client.CreateNode(context.Background(), CreateNodeRequest{
		Name:           name,
		Type:           0,
		ParentID:       parentID,
		LibraryID:      libraryID,
		ConflictPolicy: conflictPolicy,
	}, dryRun)
	if err != nil {
		return err
	}

	if jsonOut {
		if !dryRun {
			// 兼容既有脚本：非 dry-run 维持历史输出（仅 node 对象）。
			return a.printJSON(created)
		}
		return a.printJSON(map[string]any{
			"dryRun": dryRun,
			"node":   created,
		})
	}
	if dryRun {
		a.printMessage("output.fs.mkdir.preview", messageArgs{"name": created.Name, "libraryID": created.LibraryID, "parentID": created.ParentID})
		return nil
	}
	a.printMessage("output.fs.mkdir.succeeded", messageArgs{
		"id":        created.ID,
		"name":      created.Name,
		"libraryID": created.LibraryID,
		"parentID":  created.ParentID,
	})
	return nil
}

func (a *App) runFSRename(args []string) error {
	fs := a.newFlagSet("fs rename")

	var (
		baseURL string
		nodeID  uint64
		name    string
		ext     *string
		dryRun  bool
		jsonOut bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&nodeID, "node-id", 0, "target node id (required)")
	fs.StringVar(&name, "name", "", "new node name (required)")
	fs.Func("ext", "new file extension (empty clears it)", func(value string) error {
		ext = &value
		return nil
	})
	fs.BoolVar(&dryRun, "dry-run", false, "preview only, do not commit changes")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if nodeID == 0 {
		return errors.New("`--node-id` is required")
	}

	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("`--name` is required")
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	if err := client.RenameNode(context.Background(), nodeID, RenameNodeRequest{Name: name, Ext: ext}, dryRun); err != nil {
		return err
	}

	result := map[string]any{
		"dryRun": dryRun,
		"ok":     true,
		"nodeId": nodeID,
		"name":   name,
	}
	if ext != nil {
		result["ext"] = *ext
	}
	if jsonOut {
		return a.printJSON(result)
	}
	if dryRun {
		a.printMessage("output.fs.rename.preview", messageArgs{"id": nodeID, "name": name})
		return nil
	}
	a.printMessage("output.fs.rename.succeeded", messageArgs{"id": nodeID, "name": name})
	return nil
}

func (a *App) runFSConfigure(args []string) error {
	fs := a.newFlagSet("fs configure")

	var (
		baseURL           string
		libraryID         uint64
		expectedUpdatedAt string
		requireDirectory  bool
		nodeID            uint64
		builtInType       string
		archiveMode       string
		viewMeta          string
		dryRun            bool
		jsonOut           bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&libraryID, "library-id", 0, "optional target library scope")
	fs.StringVar(&expectedUpdatedAt, "expected-updated-at", "", "expected RFC3339 node updatedAt, preserved verbatim")
	fs.BoolVar(&requireDirectory, "require-directory", false, "reject non-directory targets")
	fs.Uint64Var(&nodeID, "node-id", 0, "target node id (required)")
	fs.StringVar(&builtInType, "built-in-type", "", "built-in viewer type")
	fs.StringVar(&archiveMode, "archive-mode", "", "archive mode: 0 or 1")
	fs.StringVar(&viewMeta, "view-meta", "", "view metadata JSON")
	fs.BoolVar(&dryRun, "dry-run", false, "preview only, do not commit changes")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if nodeID == 0 {
		return errors.New("`--node-id` is required")
	}

	provided := map[string]bool{}
	fs.Visit(func(flag *flag.Flag) {
		provided[flag.Name] = true
	})
	if !provided["built-in-type"] && !provided["archive-mode"] && !provided["view-meta"] {
		return errors.New("at least one of `--built-in-type`, `--archive-mode`, or `--view-meta` is required")
	}

	request := UpdateNodeRequest{LibraryID: libraryID, RequireDirectory: requireDirectory}
	if provided["library-id"] && libraryID == 0 {
		return errors.New("`--library-id` must be positive")
	}
	if provided["expected-updated-at"] {
		parsed, err := time.Parse(time.RFC3339Nano, expectedUpdatedAt)
		if err != nil || parsed.IsZero() {
			return errors.New("`--expected-updated-at` must be an RFC3339 timestamp")
		}
		request.ExpectedUpdatedAt = &expectedUpdatedAt
	}
	result := map[string]any{
		"dryRun": dryRun,
		"ok":     true,
		"nodeId": nodeID,
	}
	if provided["built-in-type"] {
		normalized := strings.ToUpper(strings.TrimSpace(builtInType))
		if normalized == "" {
			return errors.New("`--built-in-type` must not be empty")
		}
		request.BuiltInType = &normalized
		result["builtInType"] = normalized
	}
	if provided["archive-mode"] {
		parsed, err := strconv.Atoi(strings.TrimSpace(archiveMode))
		if err != nil || (parsed != 0 && parsed != 1) {
			return errors.New("`--archive-mode` must be 0 or 1")
		}
		request.ArchiveMode = &parsed
		result["archiveMode"] = parsed
	}
	if provided["view-meta"] {
		normalized := strings.TrimSpace(viewMeta)
		if normalized == "" {
			return errors.New("`--view-meta` must be a valid JSON object")
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(normalized), &parsed); err != nil || parsed == nil {
			return errors.New("`--view-meta` must be a valid JSON object")
		}
		request.ViewMeta = &normalized
		result["viewMeta"] = normalized
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}
	if err := client.UpdateNode(context.Background(), nodeID, request, dryRun); err != nil {
		return err
	}

	if jsonOut {
		return a.printJSON(result)
	}
	if dryRun {
		a.printMessage("output.fs.configure.preview", messageArgs{"id": nodeID})
		return nil
	}
	a.printMessage("output.fs.configure.succeeded", messageArgs{"id": nodeID})
	return nil
}

func (a *App) runFSMove(args []string) error {
	fs := a.newFlagSet("fs mv")

	var (
		baseURL         string
		libraryID       uint64
		targetLibraryID uint64
		nodeID          uint64
		nodePath        string
		newParentID     uint64
		newParentPath   string
		beforeNodeID    uint64
		name            string
		dryRun          bool
		jsonOut         bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&libraryID, "library-id", 0, "library id (required)")
	fs.Uint64Var(&nodeID, "node-id", 0, "target node id (required)")
	fs.StringVar(&nodePath, "node-path", "", "target node path from root, e.g. /docs/a.txt")
	fs.Uint64Var(&targetLibraryID, "target-library-id", 0, "destination library id (defaults to source)")
	fs.Uint64Var(&newParentID, "new-parent-id", 0, "target parent node id (required)")
	fs.StringVar(&newParentPath, "new-parent-path", "", "target parent path from root, e.g. /docs")
	fs.Uint64Var(&beforeNodeID, "before-node-id", 0, "optional sibling node id to place before")
	fs.StringVar(&name, "name", "", "optional rename while moving")
	fs.BoolVar(&dryRun, "dry-run", false, "preview only, do not commit changes")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if libraryID == 0 {
		return errors.New("`--library-id` is required")
	}

	requestedTargetLibraryID := targetLibraryID
	targetSpecified := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "target-library-id" {
			targetSpecified = true
		}
	})
	if targetLibraryID == 0 {
		if targetSpecified {
			return errors.New("--target-library-id must be positive")
		}
		targetLibraryID = libraryID
	}
	nodePath = strings.TrimSpace(nodePath)
	if nodeID > 0 && nodePath != "" {
		return errors.New("`--node-id` and `--node-path` cannot be used together")
	}
	if nodeID == 0 && nodePath == "" {
		return errors.New("one of `--node-id` or `--node-path` is required")
	}

	newParentPath = strings.TrimSpace(newParentPath)
	if newParentID > 0 && newParentPath != "" {
		return errors.New("`--new-parent-id` and `--new-parent-path` cannot be used together")
	}
	if newParentID == 0 && newParentPath == "" {
		return errors.New("one of `--new-parent-id` or `--new-parent-path` is required")
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	if nodePath != "" {
		_, node, err := resolveNodeByPath(context.Background(), client, libraryID, nodePath)
		if err != nil {
			return err
		}
		nodeID = node.ID
	}

	if newParentPath != "" {
		_, parentNode, err := resolveNodeByPath(context.Background(), client, targetLibraryID, newParentPath)
		if err != nil {
			return err
		}
		if parentNode.Type != "dir" {
			return fmt.Errorf("`--new-parent-path` must resolve to a directory, got type=%s", parentNode.Type)
		}
		newParentID = parentNode.ID
	}

	moved, err := client.MoveNodesBatch(context.Background(), MoveNodesBatchRequest{
		TargetLibraryID: requestedTargetLibraryID,
		NewParentID:     newParentID,
		BeforeNodeID:    beforeNodeID,
		LibraryID:       libraryID,
		Items: []MoveNodeBatchItemRequest{
			{
				NodeID: nodeID,
				Name:   strings.TrimSpace(name),
			},
		},
	}, dryRun)
	if err != nil {
		return err
	}

	if targetLibraryID != libraryID && (moved.MovedCount != 1 || len(moved.MovedNodeIDs) != 1 || moved.MovedNodeIDs[0] != nodeID || !slices.Contains(moved.TransferredNodeIDs, nodeID)) {
		return cliMessageError{key: "error.moveReceiptUnknown", legacyLang: zhCN}
	}
	result := map[string]any{
		"movedCount": moved.MovedCount, "movedNodeIds": moved.MovedNodeIDs, "affectedParentIds": moved.AffectedParentIDs,
		"dryRun":          dryRun,
		"ok":              true,
		"targetLibraryId": targetLibraryID,
		"nodeId":          nodeID,
		"libraryId":       libraryID,
		"newParentId":     newParentID,
		"beforeNodeId":    beforeNodeID,
	}
	if targetLibraryID != libraryID {
		result["transferredNodeIds"] = moved.TransferredNodeIDs
	}
	if strings.TrimSpace(name) != "" {
		result["name"] = strings.TrimSpace(name)
	}
	if jsonOut {
		return a.printJSON(result)
	}
	if dryRun {
		a.printMessage("output.fs.move.preview", messageArgs{"id": nodeID, "libraryID": libraryID, "parentID": newParentID, "beforeID": beforeNodeID})
		return nil
	}
	a.printMessage("output.fs.move.succeeded", messageArgs{"id": nodeID, "libraryID": libraryID, "parentID": newParentID, "beforeID": beforeNodeID})
	return nil
}

func (a *App) runFSRemove(args []string) error {
	fs := a.newFlagSet("fs rm")

	var (
		baseURL   string
		libraryID uint64
		nodeID    uint64
		pathValue string
		dryRun    bool
		jsonOut   bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&libraryID, "library-id", 0, "library id (required)")
	fs.Uint64Var(&nodeID, "node-id", 0, "target node id (required)")
	fs.StringVar(&pathValue, "path", "", "target node path from root, e.g. /docs/a.txt")
	fs.BoolVar(&dryRun, "dry-run", false, "preview only, do not commit changes")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if libraryID == 0 {
		return errors.New("`--library-id` is required")
	}

	pathValue = strings.TrimSpace(pathValue)
	if nodeID > 0 && pathValue != "" {
		return errors.New("`--node-id` and `--path` cannot be used together")
	}
	if nodeID == 0 && pathValue == "" {
		return errors.New("one of `--node-id` or `--path` is required")
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	if pathValue != "" {
		_, node, err := resolveNodeByPath(context.Background(), client, libraryID, pathValue)
		if err != nil {
			return err
		}
		nodeID = node.ID
	}

	ok, err := client.DeleteNodeTree(context.Background(), nodeID, libraryID, dryRun)
	if err != nil {
		return err
	}

	result := map[string]any{
		"dryRun":    dryRun,
		"ok":        ok,
		"nodeId":    nodeID,
		"libraryId": libraryID,
	}
	if jsonOut {
		return a.printJSON(result)
	}
	if dryRun {
		if ok {
			a.printMessage("output.trash.move.preview", messageArgs{"id": nodeID, "libraryID": libraryID})
			return nil
		}
		a.printMessage("output.trash.move.previewUnchanged", messageArgs{"id": nodeID, "libraryID": libraryID})
		return nil
	}
	if ok {
		a.printMessage("output.trash.move.succeeded", messageArgs{"id": nodeID, "libraryID": libraryID})
		return nil
	}
	a.printMessage("output.trash.move.unchanged", messageArgs{"id": nodeID, "libraryID": libraryID})
	return nil
}

func (a *App) runFSRecycleList(args []string) error {
	fs := a.newFlagSet("fs recycle ls")

	var (
		baseURL   string
		libraryID uint64
		jsonOut   bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&libraryID, "library-id", 0, "library id (required)")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if libraryID == 0 {
		return errors.New("`--library-id` is required")
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	items, err := client.ListRecycleBin(context.Background(), libraryID)
	if err != nil {
		return err
	}

	if jsonOut {
		return a.printJSON(items)
	}
	if len(items) == 0 {
		a.printMessage("output.list.empty", nil)
		return nil
	}

	for _, item := range items {
		deletedAt := "-"
		if !item.DeletedAt.IsZero() {
			deletedAt = item.DeletedAt.Format(time.RFC3339)
		}
		provider := item.StorageProvider
		bucket := item.StorageBucket
		if provider == "" && len(item.StorageLocations) > 0 {
			provider = item.StorageLocations[0].StorageProvider
			bucket = item.StorageLocations[0].StorageBucket
		}
		a.printf(
			"id=%d type=%s name=%s lib=%d parent=%d provider=%s bucket=%s deleted_at=%s descendants=%d\n",
			item.ID,
			item.Type,
			item.Name,
			item.LibraryID,
			item.ParentID,
			provider,
			bucket,
			deletedAt,
			item.DeletedDescendantCount,
		)
	}
	return nil
}

func (a *App) runFSRecycleClear(args []string) error {
	fs := a.newFlagSet("fs recycle clear")

	var (
		baseURL   string
		libraryID uint64
		dryRun    bool
		jsonOut   bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&libraryID, "library-id", 0, "library id (required)")
	fs.BoolVar(&dryRun, "dry-run", false, "preview only, do not commit changes")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if libraryID == 0 {
		return errors.New("`--library-id` is required")
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	clearedCount, err := client.ClearRecycleBin(context.Background(), libraryID, dryRun)
	if err != nil {
		return err
	}

	result := map[string]any{
		"dryRun":       dryRun,
		"libraryId":    libraryID,
		"clearedCount": clearedCount,
	}
	if jsonOut {
		return a.printJSON(result)
	}
	if dryRun {
		if clearedCount > 0 {
			a.printMessage("output.trash.clear.preview", messageArgs{"libraryID": libraryID, "count": clearedCount})
			return nil
		}
		a.printMessage("output.trash.clear.previewUnchanged", messageArgs{"libraryID": libraryID})
		return nil
	}
	if clearedCount > 0 {
		a.printMessage("output.trash.clear.succeeded", messageArgs{"libraryID": libraryID, "count": clearedCount})
		return nil
	}
	a.printMessage("output.trash.clear.unchanged", messageArgs{"libraryID": libraryID})
	return nil
}

func (a *App) runFSRecycleRestore(args []string) error {
	fs := a.newFlagSet("fs recycle restore")

	var (
		baseURL   string
		libraryID uint64
		nodeID    uint64
		dryRun    bool
		jsonOut   bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&libraryID, "library-id", 0, "library id (required)")
	fs.Uint64Var(&nodeID, "node-id", 0, "target node id in recycle bin (required)")
	fs.BoolVar(&dryRun, "dry-run", false, "preview only, do not commit changes")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if libraryID == 0 {
		return errors.New("`--library-id` is required")
	}
	if nodeID == 0 {
		return errors.New("`--node-id` is required")
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	ok, err := client.RestoreNodeTree(context.Background(), nodeID, libraryID, dryRun)
	if err != nil {
		return err
	}

	result := map[string]any{
		"dryRun":    dryRun,
		"ok":        ok,
		"nodeId":    nodeID,
		"libraryId": libraryID,
	}
	if jsonOut {
		return a.printJSON(result)
	}
	if dryRun {
		if ok {
			a.printMessage("output.trash.restore.preview", messageArgs{"id": nodeID, "libraryID": libraryID})
			return nil
		}
		a.printMessage("output.trash.restore.previewUnchanged", messageArgs{"id": nodeID, "libraryID": libraryID})
		return nil
	}
	if ok {
		a.printMessage("output.trash.restore.succeeded", messageArgs{"id": nodeID, "libraryID": libraryID})
		return nil
	}
	a.printMessage("output.trash.restore.unchanged", messageArgs{"id": nodeID, "libraryID": libraryID})
	return nil
}

func (a *App) runFSRecycleHardDelete(args []string) error {
	fs := a.newFlagSet("fs recycle hard")

	var (
		baseURL   string
		libraryID uint64
		nodeID    uint64
		dryRun    bool
		jsonOut   bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&libraryID, "library-id", 0, "library id (required)")
	fs.Uint64Var(&nodeID, "node-id", 0, "target node id in recycle bin (required)")
	fs.BoolVar(&dryRun, "dry-run", false, "preview only, do not commit changes")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if libraryID == 0 {
		return errors.New("`--library-id` is required")
	}
	if nodeID == 0 {
		return errors.New("`--node-id` is required")
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	ok, err := client.HardDeleteNodeTree(context.Background(), nodeID, libraryID, dryRun)
	if err != nil {
		return err
	}

	result := map[string]any{
		"dryRun":    dryRun,
		"ok":        ok,
		"nodeId":    nodeID,
		"libraryId": libraryID,
	}
	if jsonOut {
		return a.printJSON(result)
	}
	if dryRun {
		if ok {
			a.printMessage("output.trash.delete.preview", messageArgs{"id": nodeID, "libraryID": libraryID})
			return nil
		}
		a.printMessage("output.trash.delete.previewUnchanged", messageArgs{"id": nodeID, "libraryID": libraryID})
		return nil
	}
	if ok {
		a.printMessage("output.trash.delete.succeeded", messageArgs{"id": nodeID, "libraryID": libraryID})
		return nil
	}
	a.printMessage("output.trash.delete.unchanged", messageArgs{"id": nodeID, "libraryID": libraryID})
	return nil
}

func (a *App) runFSArchiveBatchSetBuiltInType(args []string) error {
	fs := a.newFlagSet("fs archive batch-set-built-in-type")

	var (
		baseURL string
		nodeID  uint64
		dryRun  bool
		jsonOut bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&nodeID, "node-id", 0, "archive directory node id (required, >0)")
	fs.BoolVar(&dryRun, "dry-run", false, "preview only, do not commit changes")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if nodeID == 0 {
		return errors.New("`--node-id` is required and must be greater than 0")
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	result, err := client.BatchSetArchiveChildrenBuiltInType(context.Background(), nodeID, dryRun)
	if err != nil {
		return err
	}

	if jsonOut {
		return a.printJSON(map[string]any{
			"dryRun":        dryRun,
			"nodeId":        result.NodeID,
			"libraryId":     result.LibraryID,
			"builtInType":   result.BuiltInType,
			"totalChildren": result.TotalChildren,
			"dirChildren":   result.DirChildren,
			"updatedCount":  result.UpdatedCount,
		})
	}

	if dryRun {
		a.printMessage("output.fs.archive.preview", messageArgs{
			"nodeID":      result.NodeID,
			"updated":     result.UpdatedCount,
			"directories": result.DirChildren,
			"type":        result.BuiltInType,
		})
		return nil
	}

	a.printMessage("output.fs.archive.succeeded", messageArgs{
		"nodeID":      result.NodeID,
		"updated":     result.UpdatedCount,
		"directories": result.DirChildren,
		"type":        result.BuiltInType,
	})
	return nil
}

func (a *App) runFSPathResolve(args []string) error {
	fs := a.newFlagSet("fs path resolve")

	var (
		baseURL   string
		libraryID uint64
		pathValue string
		jsonOut   bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&libraryID, "library-id", 0, "library id (required)")
	fs.StringVar(&pathValue, "path", "", "node path, e.g. /docs/ch1 (required)")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if libraryID == 0 {
		return errors.New("`--library-id` is required")
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	canonicalPath, resolvedNode, err := resolveNodeByPath(context.Background(), client, libraryID, pathValue)
	if err != nil {
		return err
	}

	result := map[string]any{
		"libraryId": libraryID,
		"path":      canonicalPath,
		"nodeId":    resolvedNode.ID,
		"node":      resolvedNode,
	}
	if jsonOut {
		return a.printJSON(result)
	}

	a.printMessage("output.fs.path.resolved", messageArgs{
		"path":      canonicalPath,
		"nodeID":    resolvedNode.ID,
		"type":      resolvedNode.Type,
		"name":      resolvedNode.Name,
		"parentID":  resolvedNode.ParentID,
		"libraryID": resolvedNode.LibraryID,
	})
	return nil
}

func findChildNodeByName(children []Node, name string) (Node, error) {
	var matched []Node
	for _, child := range children {
		if child.Name == name || domainnode.WithDisplayExtension(child.Name, child.Ext, domainnode.Type(child.Type)) == name {
			matched = append(matched, child)
		}
	}

	if len(matched) == 0 {
		return Node{}, errors.New("node not found")
	}
	if len(matched) > 1 {
		return Node{}, fmt.Errorf("ambiguous node name %q (%d matches)", name, len(matched))
	}
	return matched[0], nil
}

func resolveNodeByPath(ctx context.Context, client *Client, libraryID uint64, pathValue string) (string, Node, error) {
	canonicalPath, segments, err := normalizeNodePath(pathValue)
	if err != nil {
		return "", Node{}, err
	}

	rootID, err := client.GetLibraryRootNodeID(ctx, libraryID)
	if err != nil {
		return "", Node{}, err
	}

	currentID := rootID
	resolvedNode := Node{
		ID:        rootID,
		Type:      "dir",
		ParentID:  0,
		LibraryID: libraryID,
		Name:      "/",
	}

	for idx, segment := range segments {
		children, err := client.ListChildren(ctx, currentID, libraryID)
		if err != nil {
			return "", Node{}, err
		}

		nextNode, err := findChildNodeByName(children, segment)
		if err != nil {
			return "", Node{}, fmt.Errorf("resolve %q failed at segment %q: %w", canonicalPath, segment, err)
		}
		if idx < len(segments)-1 && nextNode.Type != "dir" {
			return "", Node{}, fmt.Errorf("resolve %q failed at segment %q: segment is not a directory", canonicalPath, segment)
		}

		currentID = nextNode.ID
		resolvedNode = nextNode
	}

	return canonicalPath, resolvedNode, nil
}

func (a *App) runFSList(args []string) error {
	fs := a.newFlagSet("fs ls")

	var (
		baseURL   string
		libraryID uint64
		nodeID    uint64
		jsonOut   bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&libraryID, "library-id", 0, "library id (required)")
	fs.Uint64Var(&nodeID, "node-id", 0, "node id (required)")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if libraryID == 0 || nodeID == 0 {
		return errors.New("`--library-id` and `--node-id` are required")
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	items, err := client.ListChildren(context.Background(), nodeID, libraryID)
	if err != nil {
		return err
	}

	if jsonOut {
		return a.printJSON(items)
	}

	if len(items) == 0 {
		a.printMessage("output.list.empty", nil)
		return nil
	}
	for _, item := range items {
		a.printf("id=%d type=%s name=%s parent=%d\n", item.ID, item.Type, item.Name, item.ParentID)
	}
	return nil
}

func (a *App) runFSSearch(args []string) error {
	fs := a.newFlagSet("fs search")

	var (
		baseURL      string
		libraryID    uint64
		keyword      string
		limit        int
		tagIDsRaw    string
		tagMatchMode string
		jsonOut      bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&libraryID, "library-id", 0, "library id (required)")
	fs.StringVar(&keyword, "keyword", "", "search keyword")
	fs.IntVar(&limit, "limit", 20, "search result limit")
	fs.StringVar(&tagIDsRaw, "tag-ids", "", "comma separated tag ids, e.g. 1,2,3")
	fs.StringVar(&tagMatchMode, "tag-match-mode", "", "tag match mode: ANY or ALL")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if libraryID == 0 {
		return errors.New("`--library-id` is required")
	}

	tagIDs, err := parseUint64CSV(tagIDsRaw)
	if err != nil {
		return err
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	items, err := client.SearchNodes(context.Background(), SearchNodesRequest{
		LibraryID:    libraryID,
		Keyword:      strings.TrimSpace(keyword),
		TagIDs:       tagIDs,
		TagMatchMode: strings.TrimSpace(tagMatchMode),
		Limit:        limit,
	})
	if err != nil {
		return err
	}

	if jsonOut {
		return a.printJSON(items)
	}

	if len(items) == 0 {
		a.printMessage("output.list.empty", nil)
		return nil
	}
	for _, item := range items {
		a.printf("id=%d type=%s name=%s lib=%d parent=%d\n", item.ID, item.Type, item.Name, item.LibraryID, item.ParentID)
	}
	return nil
}
