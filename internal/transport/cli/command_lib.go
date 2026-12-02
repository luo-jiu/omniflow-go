package cli

import (
	"context"
	"errors"
)

func (a *App) runLibraryRead(action string, args []string) error {
	fs := a.newFlagSet("lib " + action)
	baseURL := fs.String("base-url", "", "API base URL")
	libraryID := fs.Uint64("library-id", 0, "required library ID")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if *libraryID == 0 {
		return errors.New("--library-id is required")
	}
	_, client, err := a.resolveClient(*baseURL, true)
	if err != nil {
		return err
	}
	ctx := context.Background()
	if action == "tree-revision" {
		revision, err := client.GetLibraryTreeRevision(ctx, *libraryID)
		if err != nil {
			return err
		}
		if *jsonOut {
			return a.printJSON(revision)
		}
		a.printf("tree=%s labels=%s\n", revision.TreeRevision, revision.LabelRevision)
		return nil
	}
	result, err := client.GetLibrary(ctx, *libraryID)
	if err != nil {
		return err
	}
	if *jsonOut {
		return a.printJSON(result)
	}
	a.printLibrary(result)
	return nil
}

func (a *App) runLibraryList(args []string) error {
	fs := a.newFlagSet("lib ls")

	var (
		baseURL string
		lastID  uint64
		size    int
		jsonOut bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&lastID, "last-id", 0, "scroll cursor id")
	fs.IntVar(&size, "size", 10, "page size")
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

	result, err := client.ScrollLibraries(context.Background(), lastID, size)
	if err != nil {
		return err
	}

	if jsonOut {
		return a.printJSON(result)
	}

	if len(result.Items) == 0 {
		a.printMessage("output.lib.empty", nil)
		return nil
	}
	for _, item := range result.Items {
		a.printLibrary(item)
	}
	a.printf("has_more=%t\n", result.HasMore)
	return nil
}

func (a *App) printLibrary(library Library) {
	lock := ""
	if library.AccessLocked {
		lock = " access_locked=true"
	}
	a.printf("id=%d name=%s starred=%t%s\n", library.ID, library.Name, library.Starred, lock)
}
