package cli

import (
	"context"
	"errors"
	"flag"
	"strconv"
	"strings"
)

func (a *App) runStorageMigrate(args []string) error {
	fs := a.newFlagSet("storage migrate")

	var (
		baseURL        string
		libraryID      int64
		nodeID         int64
		nodeIDsRaw     string
		targetProvider string
		dryRun         bool
		jsonOut        bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Int64Var(&libraryID, "library-id", 0, "library id (required)")
	fs.Int64Var(&nodeID, "node-id", 0, "root node id")
	fs.StringVar(&nodeIDsRaw, "node-ids", "", "comma-separated root node IDs")
	fs.StringVar(&targetProvider, "target-provider", "", "target provider alias (required)")
	fs.BoolVar(&dryRun, "dry-run", false, "preview only, do not commit")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}

	if libraryID <= 0 {
		return cliMessageError{key: "error.migration.libraryID"}
	}
	var single, batch bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "node-id" {
			single = true
		}
		if f.Name == "node-ids" {
			batch = true
		}
	})
	if single == batch {
		return cliMessageError{key: "error.migration.selectRoots"}
	}
	if single && nodeID <= 0 {
		return cliMessageError{key: "error.migration.nodeID"}
	}
	var rootIDs []int64
	if batch {
		for _, part := range strings.Split(nodeIDsRaw, ",") {
			id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if err != nil || id <= 0 {
				return cliMessageError{key: "error.migration.nodeIDs"}
			}
			rootIDs = append(rootIDs, id)
		}
	}
	targetProvider = strings.TrimSpace(targetProvider)
	if targetProvider == "" {
		return cliMessageError{key: "error.migration.target"}
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	if batch {
		result, err := client.MigrationEnqueueBatch(context.Background(), MigrationEnqueueBatchRequest{
			LibraryID: libraryID, RootNodeIDs: rootIDs, TargetProvider: targetProvider,
		}, dryRun)
		if err != nil {
			return err
		}
		if jsonOut {
			return a.printJSON(result)
		}
		key := messageKey("output.migration.batch.queued")
		if dryRun {
			key = "output.migration.batch.preview"
		}
		a.printMessage(key, messageArgs{
			"tasks": len(result.Tasks), "objects": result.PlannedObjects,
			"bytes": result.PlannedBytes, "provider": targetProvider,
		})
		return nil
	}
	result, err := client.MigrationEnqueue(context.Background(), MigrationEnqueueRequest{
		LibraryID:      libraryID,
		RootNodeID:     nodeID,
		TargetProvider: targetProvider,
	}, dryRun)
	if err != nil {
		return err
	}

	if jsonOut {
		return a.printJSON(result)
	}
	if dryRun {
		a.printMessage("output.migration.enqueue.preview", messageArgs{
			"objects":  result.PlannedObjects,
			"bytes":    result.PlannedBytes,
			"provider": result.TargetProvider,
			"bucket":   result.TargetBucket,
		})
		return nil
	}
	if result.Task == nil {
		a.printMessage("output.migration.enqueue.noTask", nil)
		return nil
	}
	a.printMessage("output.migration.enqueue.succeeded", messageArgs{
		"id":       result.Task.ID,
		"status":   result.Task.Status,
		"objects":  result.PlannedObjects,
		"bytes":    result.PlannedBytes,
		"provider": result.TargetProvider,
	})
	return nil
}

func (a *App) runMigrationList(args []string) error {
	fs := a.newFlagSet("migration ls")

	var (
		baseURL    string
		libraryID  int64
		statusList string
		limit      int
		jsonOut    bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Int64Var(&libraryID, "library-id", 0, "library id filter")
	fs.StringVar(&statusList, "status", "", "comma-separated status filter (e.g. running,pending)")
	fs.IntVar(&limit, "limit", 0, "max result size")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	statuses := splitCSV(statusList)
	result, err := client.MigrationListTasks(context.Background(), libraryID, statuses, limit)
	if err != nil {
		return err
	}
	if jsonOut {
		return a.printJSON(result)
	}
	if len(result.Tasks) == 0 {
		a.printMessage("output.migration.tasks.empty", nil)
		return nil
	}
	for _, t := range result.Tasks {
		a.printf("%s  status=%-10s lib=%d node=%d target=%s progress=%d/%d bytes=%d/%d\n",
			t.ID, t.Status, t.LibraryID, t.RootNodeID, t.TargetProvider,
			t.CompletedObjects, t.TotalObjects, t.TransferredBytes, t.TotalBytes)
	}
	return nil
}

func (a *App) runMigrationStatus(args []string) error {
	fs := a.newFlagSet("migration status")

	var (
		baseURL   string
		taskID    string
		showItems bool
		jsonOut   bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.StringVar(&taskID, "task-id", "", "migration task id (required)")
	fs.BoolVar(&showItems, "items", false, "include task items")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}

	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return errors.New("`--task-id` is required")
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	taskResp, err := client.MigrationGetTask(context.Background(), taskID)
	if err != nil {
		return err
	}

	var items []MigrationTaskItem
	if showItems {
		itemResp, err := client.MigrationListTaskItems(context.Background(), taskID)
		if err != nil {
			return err
		}
		items = itemResp.Items
	}

	if jsonOut {
		payload := map[string]any{"task": taskResp.Task}
		if showItems {
			payload["items"] = items
		}
		return a.printJSON(payload)
	}

	t := taskResp.Task
	a.printMessage("output.migration.task.details", messageArgs{
		"id":         t.ID,
		"status":     t.Status,
		"libraryID":  t.LibraryID,
		"rootNodeID": t.RootNodeID,
		"target":     t.TargetProvider,
	})
	a.printMessage("output.migration.task.objects", messageArgs{
		"done":    t.CompletedObjects,
		"total":   t.TotalObjects,
		"failed":  t.FailedObjects,
		"skipped": t.SkippedObjects,
	})
	a.printMessage("output.migration.task.bytes", messageArgs{"done": t.TransferredBytes, "total": t.TotalBytes})
	if t.CurrentObjectKey != "" {
		a.printMessage("output.migration.task.current", messageArgs{"key": t.CurrentObjectKey})
	}
	if t.ErrorMessage != "" {
		a.printMessage("output.migration.task.error", messageArgs{"error": t.ErrorMessage})
	}
	if showItems {
		a.printMessage("output.migration.task.items", nil)
		for _, it := range items {
			a.printf("  #%d %-9s %d bytes  %s/%s -> %s  %s\n",
				it.ID, it.Status, it.FileSize, it.SourceProvider, it.SourceBucket, it.TargetKey, it.ErrorMessage)
		}
	}
	return nil
}

func (a *App) runMigrationCancel(args []string) error {
	fs := a.newFlagSet("migration cancel")

	var (
		baseURL string
		taskID  string
		dryRun  bool
		jsonOut bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.StringVar(&taskID, "task-id", "", "migration task id (required)")
	fs.BoolVar(&dryRun, "dry-run", false, "preview only, do not commit")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}

	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return errors.New("`--task-id` is required")
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	if err := client.MigrationCancelTask(context.Background(), taskID, dryRun); err != nil {
		return err
	}
	if jsonOut {
		return a.printJSON(map[string]any{"taskId": taskID, "dryRun": dryRun, "canceled": !dryRun})
	}
	if dryRun {
		a.printMessage("output.migration.cancel.preview", messageArgs{"id": taskID})
		return nil
	}
	a.printMessage("output.migration.cancel.succeeded", messageArgs{"id": taskID})
	return nil
}

func (a *App) runStorageDistribution(args []string) error {
	fs := a.newFlagSet("storage distribution")

	var (
		baseURL, groupBy string
		libraryID        int64
		nodeID           int64
		jsonOut          bool
	)
	fs.StringVar(&groupBy, "group-by", "provider", "group by provider or bucket")
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Int64Var(&libraryID, "library-id", 0, "library id (required)")
	fs.Int64Var(&nodeID, "node-id", 0, "root node id (required)")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}

	if libraryID <= 0 {
		return errors.New("`--library-id` is required and must be > 0")
	}
	if nodeID <= 0 {
		return errors.New("`--node-id` is required and must be > 0")
	}

	if groupBy != "provider" && groupBy != "bucket" {
		return errors.New("--group-by must be provider or bucket")
	}
	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	if groupBy == "bucket" {
		dist, err := client.BucketDistribution(context.Background(), libraryID, nodeID)
		if err != nil {
			return err
		}
		if jsonOut {
			return a.printJSON(dist)
		}
		if dist.SubfolderCount != nil {
			a.printMessage("output.storage.distribution.subfolders", messageArgs{"count": *dist.SubfolderCount})
		}
		if len(dist.ByBucket) == 0 {
			a.printMessage("output.storage.distribution.noFiles", nil)
		}
		for _, row := range dist.ByBucket {
			provider, bucket := row.Provider, row.Bucket
			if provider == "" {
				provider = "(unknown)"
			}
			if bucket == "" {
				bucket = "(unknown)"
			}
			a.printf("provider=%s bucket=%s files=%d known-bytes=%d unknown-size-files=%d\n",
				provider, bucket, row.FileCount, row.TotalBytes, row.UnknownSizeFileCount)
		}
		return nil
	}
	dist, err := client.StorageDistribution(context.Background(), libraryID, nodeID)
	if err != nil {
		return err
	}
	if jsonOut {
		return a.printJSON(dist)
	}
	if len(dist.ByProvider) == 0 {
		a.printMessage("output.storage.distribution.noObjects", nil)
		return nil
	}
	for _, e := range dist.ByProvider {
		a.printf("%-20s files=%d bytes=%d\n", e.Provider, e.FileCount, e.TotalBytes)
	}
	return nil
}

func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		v := strings.TrimSpace(p)
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}
