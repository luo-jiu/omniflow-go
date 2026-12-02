package cli

import (
	"context"
	"errors"
	"time"
)

func (a *App) runResourceMonitorSample(args []string) error {
	fs := a.newFlagSet("resource-monitor sample")

	var (
		baseURL   string
		libraryID int64
		dryRun    bool
		jsonOut   bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Int64Var(&libraryID, "library-id", 0, "optional library scope")
	fs.BoolVar(&dryRun, "dry-run", false, "preview only, do not commit")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if libraryID < 0 {
		return errors.New("`--library-id` must be >= 0")
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	sample, err := client.CaptureResourceMonitorSample(context.Background(), libraryID, dryRun)
	if err != nil {
		return err
	}

	if jsonOut {
		return a.printJSON(sample)
	}
	if dryRun {
		a.printMessage("output.monitor.sample.preview", messageArgs{
			"scope":      sample.Scope,
			"libraryID":  sample.LibraryID,
			"bytes":      sample.PhysicalBytes,
			"probeOK":    sample.ProbeOK,
			"probeTotal": sample.ProbeTotal,
		})
		return nil
	}
	a.printMessage("output.monitor.sample.succeeded", messageArgs{
		"id":         sample.ID,
		"scope":      sample.Scope,
		"libraryID":  sample.LibraryID,
		"bytes":      sample.PhysicalBytes,
		"probeOK":    sample.ProbeOK,
		"probeTotal": sample.ProbeTotal,
	})
	return nil
}

func (a *App) runResourceMonitorOverview(args []string) error {
	fs := a.newFlagSet("resource-monitor overview")
	baseURL := fs.String("base-url", "", "API base URL")
	libraryID := fs.Int64("library-id", 0, "required library ID")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if *libraryID <= 0 {
		return errors.New("`--library-id` must be positive")
	}
	_, client, err := a.resolveClient(*baseURL, true)
	if err != nil {
		return err
	}
	overview, err := client.LibraryOverview(context.Background(), *libraryID)
	if err != nil {
		return err
	}
	if *jsonOut {
		return a.printJSON(overview)
	}
	a.printf("library=%d as-of=%s recorded-bytes=%d files=%d unreachable-files=%d unknown-files=%d\n",
		overview.LibraryID, overview.GeneratedAt.Format(time.RFC3339), overview.PhysicalBytes,
		overview.FileCount, overview.UnreachableFileCount, overview.UnknownFileCount)
	for _, bucket := range overview.Buckets {
		a.printf("%s/%s  %d B  %.1f%%  files=%d  %s\n", bucket.Provider, bucket.Bucket,
			bucket.PhysicalBytes, bucket.Percent, bucket.FileCount, bucket.Status)
	}
	return nil
}
