package handler

import (
	"encoding/json"
	"strconv"
	"strings"

	"omniflow-go/internal/usecase"

	"github.com/gin-gonic/gin"
)

type TagHandler struct {
	tagUseCase *usecase.TagUseCase
}

func NewTagHandler(tagUseCase *usecase.TagUseCase) *TagHandler {
	return &TagHandler{tagUseCase: tagUseCase}
}

// GetSearchTypes 返回前端可用的搜索类型标签。
func (h *TagHandler) GetSearchTypes(ctx *gin.Context) {
	if h.tagUseCase == nil {
		InternalError(ctx, "tag service not configured")
		return
	}
	Success(ctx, h.tagUseCase.SearchType())
}

type listTagsQuery struct {
	LibraryID    *uint64 `form:"libraryId"`
	Keyword      string  `form:"keyword"`
	Limit        int     `form:"limit"`
	Cursor       string  `form:"cursor"`
	IDs          string  `form:"ids"`
	NodeID       uint64  `form:"nodeId"`
	Enabled      *int    `form:"enabled"`
	Type         string  `form:"type"`
	Scope        string  `form:"scope"`
	Dimension    string  `form:"dimension"`
	Usage        string  `form:"usage"`
	PresetsOnly  bool    `form:"presetsOnly"`
	ResourceKind string  `form:"resourceKind"`
}

type tagIDURI struct {
	TagID uint64 `uri:"tagId" binding:"required"`
}

type tagCreateRequest struct {
	LibraryID    *uint64  `json:"libraryId"`
	Name         string   `json:"name" binding:"required"`
	Type         string   `json:"type"`
	Scope        string   `json:"scope"`
	Dimension    string   `json:"dimension"`
	Usage        string   `json:"usage"`
	PresetKey    string   `json:"presetKey"`
	ResourceKind string   `json:"resourceKind"`
	TargetKinds  []string `json:"targetKinds"`
	TargetKey    string   `json:"targetKey"`
	Color        string   `json:"color"`
	TextColor    string   `json:"textColor"`
	SortOrder    *int     `json:"sortOrder"`
	Enabled      *int     `json:"enabled"`
	Description  string   `json:"description"`
}

type tagUpdateRequest struct {
	LibraryID    *uint64         `json:"libraryId"`
	Name         *string         `json:"name"`
	Type         string          `json:"type"`
	Scope        string          `json:"scope"`
	Dimension    *string         `json:"dimension"`
	ResourceKind string          `json:"resourceKind"`
	TargetKinds  *[]string       `json:"targetKinds"`
	TargetKey    string          `json:"targetKey"`
	Color        *string         `json:"color"`
	TextColor    optionalTagText `json:"textColor"`
	SortOrder    *int            `json:"sortOrder"`
	Enabled      *int            `json:"enabled"`
	Description  optionalTagText `json:"description"`
}

// ListTags 查询标签（支持按 type 过滤）。
func (h *TagHandler) ListTags(ctx *gin.Context) {
	var query listTagsQuery
	if !BindQuery(ctx, &query) {
		return
	}

	if h.tagUseCase == nil {
		InternalError(ctx, "tag service not configured")
		return
	}
	if query.LibraryID != nil {
		ids, err := parseTagIDs(query.IDs)
		if err != nil {
			BadRequest(ctx, "ids must contain at most 100 positive integers")
			return
		}
		page, err := h.tagUseCase.ListLibraryTags(ctx.Request.Context(), usecase.LibraryTagsQuery{
			Actor: actorFromContext(ctx), LibraryID: *query.LibraryID, Keyword: query.Keyword, Dimension: query.Dimension,
			Usage: query.Usage, PresetsOnly: query.PresetsOnly,
			Enabled: query.Enabled, IDs: ids, NodeID: query.NodeID, Limit: query.Limit, Cursor: query.Cursor,
		})
		if err != nil {
			HandleUseCaseError(ctx, err)
			return
		}
		Success(ctx, page)
		return
	}
	if query.Keyword != "" || query.Cursor != "" || query.Limit != 0 || query.IDs != "" ||
		query.NodeID != 0 || query.Enabled != nil || query.Usage != "" || query.PresetsOnly {
		BadRequest(ctx, "libraryId is required for resource tag search")
		return
	}

	tags, err := h.tagUseCase.List(ctx.Request.Context(), usecase.ListTagsQuery{
		Actor:        actorFromContext(ctx),
		Type:         query.Type,
		Scope:        query.Scope,
		Dimension:    query.Dimension,
		ResourceKind: query.ResourceKind,
	})
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	Success(ctx, tags)
}

// FileLabelBadges 批量读取同库节点的文件标签颜色。
func (h *TagHandler) FileLabelBadges(ctx *gin.Context) {
	var query struct {
		LibraryID uint64 `form:"libraryId" binding:"required"`
		NodeIDs   string `form:"nodeIds" binding:"required"`
	}
	if !BindQuery(ctx, &query) {
		return
	}
	ids, err := parseTagIDs(query.NodeIDs)
	if err != nil || len(ids) == 0 {
		BadRequest(ctx, "nodeIds must contain 1 to 100 positive integers")
		return
	}
	if h.tagUseCase == nil {
		InternalError(ctx, "tag service not configured")
		return
	}
	result, err := h.tagUseCase.ListFileLabelBadges(ctx.Request.Context(), actorFromContext(ctx), query.LibraryID, ids)
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	Success(ctx, result)
}

// CreateTag 新建标签。
func (h *TagHandler) CreateTag(ctx *gin.Context) {
	dryRun, ok := QueryBool(ctx, false, "dryRun", "dry_run")
	if !ok {
		return
	}
	MarkDryRunHeader(ctx, dryRun)

	var req tagCreateRequest
	if !BindJSON(ctx, &req) {
		return
	}
	if !RequireNonEmpty(ctx, req.Name, "name") {
		return
	}

	if h.tagUseCase == nil {
		InternalError(ctx, "tag service not configured")
		return
	}
	if req.LibraryID != nil {
		tag, err := h.tagUseCase.CreateLibraryTag(ctx.Request.Context(), usecase.LibraryTagCreateCommand{
			Actor: actorFromContext(ctx), LibraryID: *req.LibraryID, Name: req.Name, Dimension: req.Dimension,
			Usage: req.Usage, PresetKey: req.PresetKey,
			Color: req.Color, TextColor: req.TextColor, Description: req.Description, SortOrder: req.SortOrder, Enabled: req.Enabled, DryRun: dryRun,
		})
		if err != nil {
			HandleUseCaseError(ctx, err)
			return
		}
		SuccessWithDryRun(ctx, dryRun, tag)
		return
	}

	if req.Usage != "" || req.PresetKey != "" {
		BadRequest(ctx, "libraryId is required for tag usage and presets")
		return
	}
	tag, err := h.tagUseCase.Create(ctx.Request.Context(), usecase.CreateTagCommand{
		Actor:        actorFromContext(ctx),
		Name:         strings.TrimSpace(req.Name),
		Type:         strings.TrimSpace(req.Type),
		Scope:        strings.TrimSpace(req.Scope),
		Dimension:    strings.TrimSpace(req.Dimension),
		ResourceKind: strings.TrimSpace(req.ResourceKind),
		TargetKinds:  req.TargetKinds,
		TargetKey:    strings.TrimSpace(req.TargetKey),
		Color:        strings.TrimSpace(req.Color),
		TextColor:    strings.TrimSpace(req.TextColor),
		SortOrder:    req.SortOrder,
		Enabled:      req.Enabled,
		Description:  strings.TrimSpace(req.Description),
		DryRun:       dryRun,
	})
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	SuccessWithDryRun(ctx, dryRun, tag)
}

// UpdateTag 修改标签。
func (h *TagHandler) UpdateTag(ctx *gin.Context) {
	dryRun, ok := QueryBool(ctx, false, "dryRun", "dry_run")
	if !ok {
		return
	}
	MarkDryRunHeader(ctx, dryRun)

	var uri tagIDURI
	if !BindURI(ctx, &uri) {
		return
	}

	var req tagUpdateRequest
	if !BindJSON(ctx, &req) {
		return
	}
	if h.tagUseCase == nil {
		InternalError(ctx, "tag service not configured")
		return
	}
	if req.LibraryID != nil {
		tag, err := h.tagUseCase.UpdateLibraryTag(ctx.Request.Context(), usecase.LibraryTagUpdateCommand{
			Actor: actorFromContext(ctx), LibraryID: *req.LibraryID, TagID: uri.TagID, Name: req.Name, Dimension: req.Dimension,
			Color: req.Color, TextColor: req.TextColor.pointer(), Description: req.Description.pointer(), SortOrder: req.SortOrder, Enabled: req.Enabled, DryRun: dryRun,
		})
		if err != nil {
			HandleUseCaseError(ctx, err)
			return
		}
		SuccessWithDryRun(ctx, dryRun, tag)
		return
	}
	if !RequireNonEmpty(ctx, optionalTagString(req.Name), "name") {
		return
	}

	tag, err := h.tagUseCase.Update(ctx.Request.Context(), uri.TagID, usecase.UpdateTagCommand{
		Actor:        actorFromContext(ctx),
		Name:         optionalTagString(req.Name),
		Type:         strings.TrimSpace(req.Type),
		Scope:        strings.TrimSpace(req.Scope),
		Dimension:    optionalTagString(req.Dimension),
		ResourceKind: strings.TrimSpace(req.ResourceKind),
		TargetKinds:  req.TargetKinds,
		TargetKey:    strings.TrimSpace(req.TargetKey),
		Color:        optionalTagString(req.Color),
		TextColor:    optionalTagString(req.TextColor.pointer()),
		SortOrder:    req.SortOrder,
		Enabled:      req.Enabled,
		Description:  optionalTagString(req.Description.pointer()),
		DryRun:       dryRun,
	})
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	SuccessWithDryRun(ctx, dryRun, tag)
}

// DeleteTag 删除标签（软删除）。
func (h *TagHandler) DeleteTag(ctx *gin.Context) {
	dryRun, ok := QueryBool(ctx, false, "dryRun", "dry_run")
	if !ok {
		return
	}
	MarkDryRunHeader(ctx, dryRun)

	var uri tagIDURI
	if !BindURI(ctx, &uri) {
		return
	}

	if h.tagUseCase == nil {
		InternalError(ctx, "tag service not configured")
		return
	}
	var query struct {
		LibraryID *uint64 `form:"libraryId"`
	}
	if !BindQuery(ctx, &query) {
		return
	}
	if query.LibraryID != nil {
		err := h.tagUseCase.DeleteLibraryTag(ctx.Request.Context(), usecase.LibraryTagDeleteCommand{
			Actor: actorFromContext(ctx), LibraryID: *query.LibraryID, TagID: uri.TagID, DryRun: dryRun,
		})
		if err != nil {
			HandleUseCaseError(ctx, err)
			return
		}
		SuccessNoDataWithDryRun(ctx, dryRun)
		return
	}

	if err := h.tagUseCase.Delete(ctx.Request.Context(), usecase.DeleteTagCommand{
		Actor:  actorFromContext(ctx),
		TagID:  uri.TagID,
		DryRun: dryRun,
	}); err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	SuccessNoDataWithDryRun(ctx, dryRun)
}

func optionalTagString(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

// optionalTagText 区分省略字段与显式 null；null/空字符串均清空可选文本。
type optionalTagText struct {
	value   string
	present bool
}

func (v *optionalTagText) UnmarshalJSON(data []byte) error {
	v.present = true
	if string(data) == "null" {
		v.value = ""
		return nil
	}
	return json.Unmarshal(data, &v.value)
}

func (v optionalTagText) pointer() *string {
	if !v.present {
		return nil
	}
	return &v.value
}

func parseTagIDs(raw string) ([]uint64, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 100 {
		return nil, strconv.ErrRange
	}
	result := make([]uint64, 0, len(parts))
	for _, part := range parts {
		id, err := strconv.ParseUint(strings.TrimSpace(part), 10, 64)
		if err != nil || id == 0 {
			return nil, strconv.ErrSyntax
		}
		result = append(result, id)
	}
	return result, nil
}
