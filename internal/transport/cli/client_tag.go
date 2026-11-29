package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// LibraryTagQuery 与库标签的服务端分页契约一致。
type LibraryTagQuery struct {
	LibraryID   uint64
	NodeID      uint64
	Keyword     string
	Dimension   string
	Usage       string
	PresetsOnly bool
	Cursor      string
	IDs         string
	Enabled     string
	Limit       int
}

// LibraryTagMutation 只提交用户明确提供的字段。
type LibraryTagMutation struct {
	LibraryID   uint64  `json:"libraryId"`
	Name        *string `json:"name,omitempty"`
	Dimension   *string `json:"dimension,omitempty"`
	Usage       *string `json:"usage,omitempty"`
	PresetKey   *string `json:"presetKey,omitempty"`
	Color       *string `json:"color,omitempty"`
	TextColor   *string `json:"textColor,omitempty"`
	Description *string `json:"description,omitempty"`
	SortOrder   *int    `json:"sortOrder,omitempty"`
	Enabled     *int    `json:"enabled,omitempty"`
}

// ListLibraryTags 只读取一页，不在客户端拉取完整词表。
func (c *Client) ListLibraryTags(ctx context.Context, input LibraryTagQuery) (map[string]any, error) {
	query := url.Values{"libraryId": {strconv.FormatUint(input.LibraryID, 10)}, "limit": {strconv.Itoa(input.Limit)}}
	for key, value := range map[string]string{"keyword": input.Keyword, "dimension": input.Dimension,
		"usage": input.Usage, "cursor": input.Cursor, "ids": input.IDs, "enabled": input.Enabled} {
		if value != "" {
			query.Set(key, value)
		}
	}
	if input.PresetsOnly {
		query.Set("presetsOnly", "1")
	}
	if input.NodeID != 0 {
		query.Set("nodeId", strconv.FormatUint(input.NodeID, 10))
	}
	var out map[string]any
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/tags", query, nil, true, &out)
	return out, err
}

// ListFileLabelBadges 按资料库批量查询节点文件标签。
func (c *Client) ListFileLabelBadges(ctx context.Context, libraryID uint64, nodeIDs string) (map[string]any, error) {
	query := url.Values{"libraryId": {strconv.FormatUint(libraryID, 10)}, "nodeIds": {nodeIDs}}
	var out map[string]any
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/nodes/file-labels", query, nil, true, &out)
	return out, err
}

// SaveLibraryTag 使用现有路径创建或增量修改库标签，并透传 dry-run 回执。
func (c *Client) SaveLibraryTag(ctx context.Context, tagID uint64, input LibraryTagMutation, dryRun bool) (map[string]any, error) {
	method, path := http.MethodPost, "/api/v1/tags"
	if tagID != 0 {
		method, path = http.MethodPut, fmt.Sprintf("/api/v1/tags/%d", tagID)
	}
	var out map[string]any
	err := c.doJSON(ctx, method, path, withDryRunQuery(nil, dryRun), input, true, &out)
	return out, err
}

// DeleteLibraryTag 删除明确资料库内的标签，不自动重试未知提交。
func (c *Client) DeleteLibraryTag(ctx context.Context, libraryID, tagID uint64, dryRun bool) error {
	query := withDryRunQuery(url.Values{"libraryId": {strconv.FormatUint(libraryID, 10)}}, dryRun)
	return c.doJSON(ctx, http.MethodDelete, fmt.Sprintf("/api/v1/tags/%d", tagID), query, nil, true, nil)
}
