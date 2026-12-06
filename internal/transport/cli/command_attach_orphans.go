package cli

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type attachOrphansResult struct {
	FolderID uint64 `json:"folderId,omitempty"`
	Attached int64  `json:"attached"`
	Bytes    int64  `json:"bytes"`
	Skipped  int64  `json:"skipped"`
	DryRun   bool   `json:"dryRun"`
}

func (a *App) runAttachOrphans(args []string) error {
	fs := a.newFlagSet("storage attach-orphans")
	libraryID := fs.Uint64("library-id", 0, "library ID")
	folder := fs.String("folder-name", "", "new folder name")
	baseURL := fs.String("base-url", "", "API base URL")
	dryRun := fs.Bool("dry-run", false, "preview")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if *libraryID == 0 {
		return cliMessageError{key: "error.cliSession.libraryID"}
	}
	if strings.TrimSpace(*folder) == "" {
		return cliMessageError{key: "error.attachOrphans.folder"}
	}
	_, client, err := a.resolveClient(*baseURL, true)
	if err != nil {
		return err
	}
	result, err := client.attachStorageOrphans(context.Background(), *libraryID, *folder, *dryRun)
	if err != nil {
		return err
	}
	if *asJSON {
		return a.printJSON(result)
	}
	key := messageKey("output.attachOrphans.done")
	if *dryRun {
		key = "output.attachOrphans.preview"
	}
	a.printMessage(key, messageArgs{"attached": result.Attached, "bytes": result.Bytes, "skipped": result.Skipped})
	return nil
}

func (c *Client) attachStorageOrphans(ctx context.Context, libraryID uint64, folder string, dryRun bool) (*attachOrphansResult, error) {
	path := fmt.Sprintf("/api/v1/libraries/%d/storage-orphans/attach", libraryID)
	body := map[string]string{"folderName": folder}
	client := *c
	httpClient := *c.httpClient
	httpClient.Timeout = 130 * time.Second
	client.httpClient = &httpClient
	var result *attachOrphansResult
	if err := client.doJSON(ctx, http.MethodPost, path, withDryRunQuery(nil, dryRun), body, true, &result); err != nil {
		return nil, err
	}
	if result == nil || result.DryRun != dryRun || (!dryRun && result.Attached > 0 && result.FolderID == 0) {
		return nil, cliMessageError{key: "error.attachOrphans.invalid"}
	}
	return result, nil
}
