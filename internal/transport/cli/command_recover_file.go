package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	_ "golang.org/x/image/webp"
)

const maxRecoveryFileSize = 8 << 20

func (a *App) recoveryCommand(kind string) *command {
	name := "recover-" + kind
	return &command{
		Name: name, Summary: messageKey("help.storage." + name + ".summary"),
		Usage: "of storage " + name + " --library-id <id> --output-dir <dir> [--provider <alias>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--output-dir <dir>", "help.flag.recoveryOutputDir"},
			{"--provider <alias>", "help.flag.recoveryProvider"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{"of storage " + name + " --library-id 3 --output-dir ./downloads --json"},
		Run:      func(args []string) error { return a.runRecoverFile(kind, args) },
	}
}

func (a *App) runRecoverFile(kind string, args []string) error {
	fs := a.newFlagSet("storage recover-" + kind)
	libraryID := fs.Uint64("library-id", 0, "library ID")
	dir := fs.String("output-dir", "", "local output directory")
	provider := fs.String("provider", "", "storage provider alias")
	baseURL := fs.String("base-url", "", "API base URL")
	dry := fs.Bool("dry-run", false, "preview")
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
	dest, err := filepath.Abs(*dir)
	if *dir == "" || err != nil {
		return cliMessageError{key: "error.recoverFile.directory", cause: err}
	}
	info, err := os.Stat(dest)
	if err != nil || !info.IsDir() {
		return cliMessageError{key: "error.recoverFile.directory", cause: err}
	}
	_, client, err := a.resolveClient(*baseURL, true)
	if err != nil {
		return err
	}
	ctx, cancel := client.sessionContext(context.Background())
	defer cancel()
	id, ext, data, err := client.readRecoveryFile(ctx, *libraryID, strings.TrimSpace(*provider), kind)
	if err != nil {
		return err
	}
	path := filepath.Join(dest, fmt.Sprintf("recovered-%d.%s", id, ext))
	if err := saveRecoveryFile(ctx, path, data, *dry); err != nil {
		return cliMessageError{key: "error.recoverFile.save", cause: err}
	}
	if *asJSON {
		return a.printJSON(map[string]any{"path": path, "storageObjectId": id, "size": len(data), "dryRun": *dry})
	}
	key := messageKey("output.recoverFile.saved")
	if *dry {
		key = "output.recoverFile.preview"
	}
	a.printMessage(key, messageArgs{"path": path})
	return nil
}

func (c *Client) readRecoveryFile(ctx context.Context, libraryID uint64, provider, kind string) (int64, string, []byte, error) {
	apiPath := fmt.Sprintf("/api/v1/libraries/%d/storage-orphans/%s", libraryID, kind)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+apiPath, nil)
	if err != nil {
		return 0, "", nil, err
	}
	if provider != "" {
		req.URL.RawQuery = url.Values{"provider": {provider}}.Encode()
	}
	if err := c.authenticateAPIRequest(req, apiPath); err != nil {
		return 0, "", nil, err
	}
	client := *c.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var envelope apiEnvelope
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&envelope)
		return 0, "", nil, envelope.apiError(resp.StatusCode)
	}
	invalid := cliMessageError{key: "error.recoverFile.invalid"}
	id, err := strconv.ParseInt(resp.Header.Get("X-OmniFlow-Storage-Object-Id"), 10, 64)
	if err != nil || id <= 0 || resp.ContentLength > maxRecoveryFileSize {
		return 0, "", nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRecoveryFileSize+1))
	if err != nil {
		return 0, "", nil, err
	}
	if len(data) > maxRecoveryFileSize || (resp.ContentLength >= 0 && int64(len(data)) != resp.ContentLength) {
		return 0, "", nil, invalid
	}
	contentType, _, mimeErr := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if kind == "file" {
		if mimeErr != nil || contentType != "application/octet-stream" || len(data) == 0 {
			return 0, "", nil, invalid
		}
		return id, "bin", data, nil
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	ext := map[string]string{"jpeg": "jpg", "png": "png", "gif": "gif", "webp": "webp"}[format]
	if err != nil || config.Width <= 0 || config.Height <= 0 || ext == "" || mimeErr != nil || contentType != "image/"+format {
		return 0, "", nil, invalid
	}
	return id, ext, data, nil
}

func saveRecoveryFile(ctx context.Context, path string, data []byte, dry bool) error {
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return os.ErrExist
		}
		return err
	}
	if dry {
		return ctx.Err()
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".omniflow-recovery-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr, ctx.Err()); err != nil {
		return err
	}
	// 临时文件与结果同目录。原子发布时保留其他进程刚创建的同名文件。
	return os.Link(file.Name(), path)
}
