package cli

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type mountedCleanupResult struct {
	Pending         int64  `json:"pending"`
	Resuming        bool   `json:"resuming"`
	DryRun          bool   `json:"dryRun"`
	Plan            string `json:"plan"`
	Files           int64  `json:"files"`
	CatalogRecords  int64  `json:"catalogRecords"`
	LocalObjects    int64  `json:"localObjects"`
	LocalBytes      int64  `json:"localBytes"`
	RetainedObjects int64  `json:"retainedObjects"`
	RetainedBytes   int64  `json:"retainedBytes"`
	SharedObjects   int64  `json:"sharedObjects"`
}

type mountedCleanupRequest struct {
	FolderID        uint64 `json:"folderId"`
	DeleteBytesFrom string `json:"deleteBytesFrom"`
	KeepBytesFrom   string `json:"keepBytesFrom"`
	Plan            string `json:"plan,omitempty"`
}

func (a *App) runCleanupMounted(args []string) error {
	fs := a.newFlagSet("storage cleanup-mounted")
	libraryID := fs.Uint64("library-id", 0, "library ID")
	var req mountedCleanupRequest
	fs.Uint64Var(&req.FolderID, "folder-id", 0, "folder ID")
	fs.StringVar(&req.DeleteBytesFrom, "delete-bytes-from", "", "storage to clean")
	fs.StringVar(&req.KeepBytesFrom, "keep-bytes-from", "", "storage to preserve")
	fs.StringVar(&req.Plan, "plan", "", "preview plan")
	baseURL := fs.String("base-url", "", "API base URL")
	dryRun := fs.Bool("dry-run", false, "preview")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if *libraryID == 0 || req.FolderID == 0 {
		return cliMessageError{key: "error.cleanupMounted.ids"}
	}
	req.DeleteBytesFrom = strings.TrimSpace(req.DeleteBytesFrom)
	req.KeepBytesFrom = strings.TrimSpace(req.KeepBytesFrom)
	if req.DeleteBytesFrom == "" || req.KeepBytesFrom == "" || strings.EqualFold(req.DeleteBytesFrom, req.KeepBytesFrom) {
		return cliMessageError{key: "error.cleanupMounted.providers"}
	}
	if *dryRun && req.Plan != "" || !*dryRun && !validCleanupPlan(req.Plan) {
		return cliMessageError{key: "error.cleanupMounted.plan"}
	}
	_, client, err := a.resolveClient(*baseURL, true)
	if err != nil {
		return err
	}
	result, err := client.cleanupMountedStorage(context.Background(), *libraryID, req, *dryRun)
	if err != nil {
		return err
	}
	if *asJSON {
		return a.printJSON(result)
	}
	key := messageKey("output.cleanupMounted.done")
	if *dryRun {
		key = "output.cleanupMounted.preview"
	}
	a.printMessage(key, messageArgs{"files": result.Files, "records": result.CatalogRecords, "deleteAlias": req.DeleteBytesFrom,
		"deleted": result.LocalObjects, "keepAlias": req.KeepBytesFrom, "retained": result.RetainedObjects, "shared": result.SharedObjects})
	if *dryRun {
		if result.Resuming {
			a.printMessage("output.cleanupMounted.pending", messageArgs{"pending": result.Pending})
		}
		a.printMessage("output.cleanupMounted.plan", messageArgs{"plan": result.Plan})
	}
	return nil
}

func validCleanupPlan(plan string) bool {
	if len(plan) != 64 || strings.ToLower(plan) != plan {
		return false
	}
	_, err := hex.DecodeString(plan)
	return err == nil
}

func (c *Client) cleanupMountedStorage(ctx context.Context, libraryID uint64, req mountedCleanupRequest, dryRun bool) (*mountedCleanupResult, error) {
	path := fmt.Sprintf("/api/v1/libraries/%d/storage-orphans/cleanup-mounted", libraryID)
	client := *c
	httpClient := *c.httpClient
	httpClient.Timeout = 10*time.Minute + 10*time.Second
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.httpClient = &httpClient
	var result *mountedCleanupResult
	query := url.Values{"dryRun": {strconv.FormatBool(dryRun)}}
	if err := client.doJSON(ctx, http.MethodPost, path, query, req, true, &result); err != nil {
		return nil, err
	}
	if result == nil || result.DryRun != dryRun || !validCleanupPlan(result.Plan) || !dryRun && result.Plan != req.Plan {
		return nil, cliMessageError{key: "error.cleanupMounted.invalid"}
	}
	return result, nil
}
