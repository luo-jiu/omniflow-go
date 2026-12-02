package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/google/uuid"
	"net/http"
	"net/url"
	"time"

	domainnode "omniflow-go/internal/domain/node"
)

// CopyNodeRequest 默认使用源资料库，目标目录可以位于显式指定的另一资料库。
type CopyNodeRequest struct {
	OperationID     string `json:"operationId,omitempty"`
	LibraryID       uint64 `json:"libraryId"`
	TargetLibraryID uint64 `json:"targetLibraryId,omitempty"`
	ParentID        uint64 `json:"parentId"`
	Name            string `json:"name,omitempty"`
	Recursive       bool   `json:"recursive"`
	ConflictPolicy  string `json:"conflictPolicy,omitempty"`
}

// CopyNode 通过 HTTP 复制节点，不自动重试结果不明的写请求。
func (c *Client) CopyNode(ctx context.Context, nodeID uint64, req CopyNodeRequest, dryRun bool) (map[string]any, error) {
	var out map[string]any
	copyClient := *c
	httpClient := *c.httpClient
	httpClient.Timeout = 130 * time.Second
	copyClient.httpClient = &httpClient
	err := copyClient.doJSON(ctx, http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/copy", nodeID), withDryRunQuery(nil, dryRun), req, true, &out)
	return out, err
}

func (a *App) runFSCopy(args []string) error {
	fs := a.newFlagSet("fs cp")
	var baseURL, nodePath, parentPath string
	var nodeID uint64
	var req CopyNodeRequest
	var dryRun, jsonOut, async bool
	fs.BoolVar(&async, "async", false, "submit a tracked copy and return its operation ID")
	fs.StringVar(&req.OperationID, "operation-id", "", "stable UUID for resumable lookup and replay")
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&req.LibraryID, "library-id", 0, "source library id (required)")
	fs.Uint64Var(&nodeID, "node-id", 0, "source node id")
	fs.StringVar(&nodePath, "node-path", "", "source display path from library root")
	fs.Uint64Var(&req.TargetLibraryID, "target-library-id", 0, "destination library id (defaults to source library)")
	fs.Uint64Var(&req.ParentID, "parent-id", 0, "destination directory id")
	fs.StringVar(&parentPath, "parent-path", "", "destination directory path from its library root")
	fs.StringVar(&req.Name, "name", "", "optional complete filename")
	fs.StringVar(&req.ConflictPolicy, "conflict-policy", "error", "error or auto_rename")
	fs.BoolVar(&req.Recursive, "recursive", false, "explicitly copy directory contents")
	fs.BoolVar(&dryRun, "dry-run", false, "validate without committing or writing objects")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if req.OperationID != "" && !canonicalCopyID(req.OperationID) {
		return errors.New("--operation-id must be a canonical nonzero UUID")
	}
	if async && req.OperationID == "" {
		req.OperationID = uuid.NewString()
	}
	if req.LibraryID == 0 {
		return errors.New("--library-id is required")
	}
	targetLibraryID := req.LibraryID
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "target-library-id" {
			targetLibraryID = req.TargetLibraryID
		}
	})
	if targetLibraryID == 0 {
		return errors.New("--target-library-id must be positive")
	}
	if err := validateIDOrPath(fs, "node-id", nodeID, "node-path", nodePath); err != nil {
		return err
	}
	if err := validateIDOrPath(fs, "parent-id", req.ParentID, "parent-path", parentPath); err != nil {
		return err
	}
	if req.ConflictPolicy != "error" && req.ConflictPolicy != "auto_rename" {
		return errors.New("--conflict-policy must be error or auto_rename")
	}
	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}
	ctx := context.Background()
	if nodeID == 0 {
		nodeID, err = client.resolveNodeDisplayPath(ctx, req.LibraryID, nodePath, "")
		if err != nil {
			return fmt.Errorf("resolve --node-path: %w", err)
		}
	}
	if req.ParentID == 0 {
		req.ParentID, err = client.resolveNodeDisplayPath(ctx, targetLibraryID, parentPath, domainnode.TypeDirectory)
		if err != nil {
			return fmt.Errorf("resolve --parent-path: %w", err)
		}
	}
	out, err := client.CopyNode(ctx, nodeID, req, dryRun)
	if err != nil {
		if req.OperationID != "" && !dryRun {
			return cliMessageError{
				key:   "error.copyOperation",
				args:  messageArgs{"operationID": req.OperationID},
				cause: err,
			}
		}
		return err
	}
	if jsonOut {
		return a.printJSON(out)
	}
	if req.OperationID != "" && !dryRun {
		a.printMessage("output.fs.copy.receipt", messageArgs{"operationID": req.OperationID, "state": out["state"]})
		return nil
	}
	a.printMessage("output.fs.copy.result", messageArgs{"dryRun": dryRun, "count": out["copiedCount"], "node": out["node"]})
	return nil
}

func canonicalCopyID(operation string) bool {
	id, err := uuid.Parse(operation)
	return err == nil && id != uuid.Nil && id.String() == operation
}

// CopyTasks 查询本人操作。指定操作 ID 返回可核对的永久回执。
func (c *Client) CopyTasks(ctx context.Context, operation string, visibleOnly bool) (any, error) {
	path := "/api/v1/copy-tasks"
	query := url.Values{}
	if operation != "" {
		path += "/" + url.PathEscape(operation)
	} else if visibleOnly {
		query.Set("visibleOnly", "true")
	}
	var out any
	err := c.doJSON(ctx, http.MethodGet, path, query, nil, true, &out)
	return out, err
}

func (a *App) runFSCopyTasks(args []string) error {
	fs := a.newFlagSet("fs copy-tasks")
	var base, op string
	var jsonOut, visibleOnly bool
	fs.StringVar(&op, "operation-id", "", "copy operation UUID")
	fs.StringVar(&base, "base-url", "", "API base URL")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	fs.BoolVar(&visibleOnly, "visible-only", false, "list slow or failed tasks")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if op != "" && (!canonicalCopyID(op) || visibleOnly) {
		return errors.New("--operation-id requires a canonical nonzero UUID and excludes --visible-only")
	}
	_, client, err := a.resolveClient(base, true)
	if err != nil {
		return err
	}
	out, err := client.CopyTasks(context.Background(), op, visibleOnly)
	if err != nil {
		return err
	}
	if jsonOut {
		return a.printJSON(out)
	}
	rows, ok := out.([]any)
	if !ok {
		rows = []any{out}
	}
	for _, row := range rows {
		task, ok := row.(map[string]any)
		if !ok {
			return errors.New("invalid copy task response")
		}
		a.printf("%v  %v  %v  files=%v/%v bytes=%v/%v\n", task["operationId"], task["state"], task["displayName"],
			task["completedFiles"], task["totalFiles"], task["transferredBytes"], task["totalBytes"])
	}
	return nil
}
