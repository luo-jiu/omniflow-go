package cli

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	domainnode "omniflow-go/internal/domain/node"
)

type sortChildrenRequest struct {
	LibraryID uint64   `json:"libraryId"`
	By        string   `json:"by"`
	Direction string   `json:"direction"`
	NodeIDs   []uint64 `json:"nodeIds,omitempty"`
}

type sortChildrenResult struct {
	ParentID     uint64 `json:"parentId"`
	LibraryID    uint64 `json:"libraryId"`
	SortedCount  int    `json:"sortedCount"`
	ChangedCount int    `json:"changedCount"`
}

// 只提交一次，目录并发变化时由调用者重新确认选区。
func (c *Client) sortChildren(ctx context.Context, parentID uint64, req sortChildrenRequest, dryRun bool) (sortChildrenResult, error) {
	var out sortChildrenResult
	path := fmt.Sprintf("/api/v1/nodes/%d/children/sort", parentID)
	err := c.doJSON(ctx, http.MethodPatch, path, withDryRunQuery(nil, dryRun), req, true, &out)
	if err != nil {
		if api, ok := err.(*APIError); ok && api.StatusCode == http.StatusConflict && len(req.NodeIDs) > 0 {
			return out, cliMessageError{key: "error.fs.sort.conflict", cause: err}
		}
		return out, err
	}
	if out.LibraryID != req.LibraryID || out.ParentID != parentID || out.ChangedCount < 0 || out.ChangedCount > out.SortedCount ||
		(len(req.NodeIDs) > 0 && out.SortedCount != len(req.NodeIDs)) {
		return out, cliMessageError{key: "error.fs.sort.result"}
	}
	return out, nil
}

// 只允许省略 --node-ids 表示整个目录。显式空值、重复参数或无效选区不能扩大操作范围。
func sortSelection(values []string) ([]uint64, error) {
	if len(values) == 0 {
		return nil, nil
	}
	invalid := cliMessageError{key: "error.fs.sort.selection"}
	if len(values) != 1 {
		return nil, invalid
	}
	parts := strings.Split(values[0], ",")
	if len(parts) < 2 {
		return nil, invalid
	}
	ids := make([]uint64, len(parts))
	seen := make(map[uint64]bool, len(parts))
	for i, part := range parts {
		id, err := strconv.ParseUint(strings.TrimSpace(part), 10, 63)
		if err != nil || id == 0 || seen[id] {
			return nil, invalid
		}
		ids[i], seen[id] = id, true
	}
	return ids, nil
}

func (a *App) runFSSort(args []string) error {
	fs := a.newFlagSet("fs sort")
	var baseURL, parentPath string
	var parentID uint64
	var req sortChildrenRequest
	var selections []string
	var dryRun, jsonOut bool
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&req.LibraryID, "library-id", 0, "library id (required)")
	fs.Uint64Var(&parentID, "parent-id", 0, "parent directory id")
	fs.StringVar(&parentPath, "parent-path", "", "parent path from library root")
	fs.StringVar(&req.By, "by", "", "name, createdAt or updatedAt")
	fs.StringVar(&req.Direction, "direction", "asc", "asc or desc")
	fs.Func("node-ids", "consecutive sibling ids in current order", func(raw string) error {
		selections = append(selections, raw)
		return nil
	})
	fs.BoolVar(&dryRun, "dry-run", false, "preview without saving")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if req.LibraryID == 0 || req.LibraryID > math.MaxInt64 || parentID > math.MaxInt64 ||
		validateIDOrPath(fs, "parent-id", parentID, "parent-path", parentPath) != nil {
		return cliMessageError{key: "error.fs.sort.target"}
	}
	if req.By != "name" && req.By != "createdAt" && req.By != "updatedAt" {
		return cliMessageError{key: "error.fs.sort.by"}
	}
	if req.Direction != "asc" && req.Direction != "desc" {
		return cliMessageError{key: "error.fs.sort.direction"}
	}
	var err error
	req.NodeIDs, err = sortSelection(selections)
	if err != nil {
		return err
	}
	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}
	ctx := context.Background()
	if parentID == 0 {
		parentID, err = client.resolveNodeDisplayPath(ctx, req.LibraryID, parentPath, domainnode.TypeDirectory)
		if err != nil {
			return err
		}
	}
	out, err := client.sortChildren(ctx, parentID, req, dryRun)
	if err != nil {
		return err
	}
	if jsonOut {
		return a.printJSON(out)
	}
	key := messageKey("output.fs.sort.succeeded")
	if dryRun {
		key = "output.fs.sort.preview"
	}
	a.printMessage(key, messageArgs{"parentID": out.ParentID, "sorted": out.SortedCount, "changed": out.ChangedCount})
	return nil
}
