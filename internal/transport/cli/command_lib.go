package cli

import (
	"context"
	"errors"
)

func (a *App) runLibraryGet(args []string) error {
	fs := a.newFlagSet("lib get")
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
	result, err := client.GetLibrary(context.Background(), *libraryID)
	if err != nil {
		return err
	}
	if *jsonOut {
		return a.printJSON(result)
	}
	a.printf("id=%d name=%s starred=%t\n", result.ID, result.Name, result.Starred)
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
		a.println("(no libraries)")
		return nil
	}
	for _, item := range result.Items {
		a.printf("id=%d name=%s starred=%t\n", item.ID, item.Name, item.Starred)
	}
	a.printf("has_more=%t\n", result.HasMore)
	return nil
}
