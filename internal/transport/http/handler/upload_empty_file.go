package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"omniflow-go/internal/usecase"

	"github.com/gin-gonic/gin"
)

// CreateEmptyFile 创建带零字节内容的文件，只有明确的预演参数才进入预演。
func (h *UploadHandler) CreateEmptyFile(ctx *gin.Context) {
	ctx.Header("Cache-Control", "private, no-store")
	query := ctx.Request.URL.RawQuery
	if query != "" && query != "dryRun=true" {
		BadRequest(ctx, "expected no query or dryRun=true")
		return
	}
	dryRun := query == "dryRun=true"
	MarkDryRunHeader(ctx, dryRun)
	cmd, ok := h.bindEmptyFile(ctx)
	if !ok {
		return
	}
	cmd.DryRun = dryRun
	result, err := h.uc.CreateEmptyFile(ctx.Request.Context(), cmd)
	respondUseCaseWithDryRun(ctx, dryRun, result, err)
}

// ReconcileEmptyFile 用相同请求核对创建回执，文件名和存储选择不进入 URL。
func (h *UploadHandler) ReconcileEmptyFile(ctx *gin.Context) {
	ctx.Header("Cache-Control", "private, no-store")
	if ctx.Request.URL.RawQuery != "" {
		BadRequest(ctx, "empty file status takes no query parameters")
		return
	}
	cmd, ok := h.bindEmptyFile(ctx)
	if !ok {
		return
	}
	result, err := h.uc.ReconcileEmptyFile(ctx.Request.Context(), cmd)
	respondUseCase(ctx, result, err)
}

func (h *UploadHandler) bindEmptyFile(ctx *gin.Context) (usecase.CreateEmptyFileCommand, bool) {
	var cmd usecase.CreateEmptyFileCommand
	body, err := io.ReadAll(http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 16<<10))
	if err != nil || !utf8.Valid(body) || !decodeEmptyFile(body, &cmd) {
		BadRequest(ctx, "expected clientOperationId, libraryId, parentId, name, ext and storageProvider")
		return cmd, false
	}
	if h.uc == nil {
		InternalError(ctx, "upload service not configured")
		return cmd, false
	}
	cmd.Actor = actorFromContext(ctx)
	return cmd, true
}

// 每个字段只接收一次，避免重复字段或大小写别名重写操作身份。无后缀仍须明确传空字符串。
func decodeEmptyFile(body []byte, cmd *usecase.CreateEmptyFileCommand) bool {
	var ext *string
	fields := map[string]any{
		"clientOperationId": &cmd.ClientOperationID, "libraryId": &cmd.LibraryID,
		"parentId": &cmd.ParentID, "name": &cmd.Name, "ext": &ext, "storageProvider": &cmd.StorageProvider,
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return false
	}
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] == nil || decoder.Decode(fields[key]) != nil {
			return false
		}
		delete(fields, key)
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim('}') || decoder.Decode(new(any)) != io.EOF {
		return false
	}
	if len(fields) != 0 || ext == nil || cmd.LibraryID == 0 || cmd.ParentID == 0 ||
		cmd.ClientOperationID == "" || strings.TrimSpace(cmd.Name) == "" || strings.TrimSpace(cmd.StorageProvider) == "" {
		return false
	}
	cmd.Ext = *ext
	return true
}
