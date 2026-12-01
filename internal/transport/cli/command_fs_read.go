package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"unicode/utf8"

	domainnode "omniflow-go/internal/domain/node"
)

const maxCLITextBytes = 8 << 20

func (a *App) runFSRead(args []string) error {
	fs := a.newFlagSet("fs read")
	var baseURL, filePath string
	var libraryID, nodeID uint64
	var jsonOut bool
	fs.StringVar(&baseURL, "base-url", "", "API base URL")
	fs.StringVar(&filePath, "path", "", "full library file path")
	fs.Uint64Var(&libraryID, "library-id", 0, "library id")
	fs.Uint64Var(&nodeID, "node-id", 0, "file node id")
	fs.BoolVar(&jsonOut, "json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if libraryID == 0 {
		return errors.New("--library-id is required")
	}
	if err := validateNodeSelector(fs, nodeID, filePath); err != nil {
		return err
	}
	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}
	ctx := context.Background()
	if nodeID == 0 {
		nodeID, err = client.resolveNodeDisplayPath(ctx, libraryID, filePath, domainnode.TypeFile)
		if err != nil {
			return err
		}
	}
	content, err := client.readTextFile(ctx, libraryID, nodeID)
	if err != nil {
		return err
	}
	if jsonOut {
		return a.printJSON(map[string]any{"libraryId": libraryID, "nodeId": nodeID, "content": string(content)})
	}
	_, err = a.stdout.Write(content)
	return err
}

func (c *Client) readTextFile(ctx context.Context, libraryID, nodeID uint64) ([]byte, error) {
	query := url.Values{
		"library_id": {strconv.FormatUint(libraryID, 10)},
		"node_id":    {strconv.FormatUint(nodeID, 10)},
		"expiry":     {"1"},
	}
	var link string
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/directory/link", query, nil, true, &link); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil || req.URL.Host == "" || (req.URL.Scheme != "http" && req.URL.Scheme != "https") || req.URL.User != nil {
		return nil, errors.New("invalid file content link")
	}
	// 文件流只需要短期链接，避免携带登录头、Cookie 或在重定向中暴露凭证。
	download := &http.Client{
		Transport:     c.httpClient.Transport,
		Timeout:       c.httpClient.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := download.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, fmt.Errorf("fetch file content: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var envelope apiEnvelope
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&envelope)
		return nil, &APIError{StatusCode: resp.StatusCode, Code: envelope.Code, Message: envelope.Message,
			RequestID: envelope.RequestID}
	}
	if resp.ContentLength > maxCLITextBytes {
		return nil, errors.New("content exceeds 8 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCLITextBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxCLITextBytes {
		return nil, errors.New("content exceeds 8 MiB")
	}
	if !utf8.Valid(data) {
		return nil, errors.New("content is not valid UTF-8")
	}
	return data, nil
}
