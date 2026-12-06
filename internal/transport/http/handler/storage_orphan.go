package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"omniflow-go/internal/usecase"
)

func (h *DirectoryHandler) RecoverOrphanImage(ctx *gin.Context) { h.recoverOrphan(ctx, true) }
func (h *DirectoryHandler) RecoverOrphanFile(ctx *gin.Context)  { h.recoverOrphan(ctx, false) }

// AttachStorageOrphans 在资料库根目录下为未引用对象建立文件节点。
func (h *DirectoryHandler) AttachStorageOrphans(ctx *gin.Context) {
	ctx.Header("Cache-Control", "private, no-store")
	var uri struct {
		LibraryID uint64 `uri:"libraryId" binding:"required"`
	}
	if !BindURI(ctx, &uri) {
		return
	}
	dryRun, ok := storageOrphanDryRun(ctx, false)
	if !ok {
		return
	}
	var req struct {
		FolderName string `json:"folderName"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil || decoder.Decode(new(any)) != io.EOF || strings.TrimSpace(req.FolderName) == "" {
		BadRequest(ctx, "expected a JSON object containing folderName")
		return
	}
	if h.directoryUseCase == nil {
		InternalError(ctx, "directory service not configured")
		return
	}
	deadline := time.Now().Add(usecase.AttachStorageOrphansTimeout + 5*time.Second)
	if err := http.NewResponseController(ctx.Writer).SetWriteDeadline(deadline); err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	result, err := h.directoryUseCase.AttachStorageOrphans(ctx.Request.Context(), usecase.AttachStorageOrphansCommand{
		Actor: actorFromContext(ctx), LibraryID: uri.LibraryID, FolderName: req.FolderName, DryRun: dryRun,
	})
	if errors.Is(err, usecase.ErrRecoveryUnavailable) {
		respond(ctx, http.StatusServiceUnavailable, ServiceErrorCode, "storage temporarily unavailable", nil)
		return
	}
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	SuccessWithDryRun(ctx, dryRun, result)
}

func (h *DirectoryHandler) recoverOrphan(ctx *gin.Context, imageOnly bool) {
	ctx.Header("Cache-Control", "private, no-store")
	var uri struct {
		LibraryID uint64 `uri:"libraryId" binding:"required"`
	}
	var filter struct {
		Provider string `form:"provider" binding:"max=32"`
	}
	if !BindURI(ctx, &uri) || !BindQuery(ctx, &filter) {
		return
	}
	result, err := h.directoryUseCase.RecoverStorageOrphan(ctx.Request.Context(), actorFromContext(ctx), uri.LibraryID, filter.Provider, imageOnly)
	if errors.Is(err, usecase.ErrRecoveryUnavailable) {
		respond(ctx, http.StatusServiceUnavailable, ServiceErrorCode, "storage temporarily unavailable", nil)
		return
	}
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	ctx.Header("X-Content-Type-Options", "nosniff")
	ctx.Header("Content-Disposition", fmt.Sprintf("attachment; filename=\"recovered-%d.%s\"", result.ObjectID, result.Extension))
	ctx.Header("X-OmniFlow-Storage-Object-Id", strconv.FormatInt(result.ObjectID, 10))
	ctx.Data(http.StatusOK, result.ContentType, result.Bytes)
}

// storageOrphanDryRun 拒绝有歧义的写入模式，避免预演参数拼错后提交。
func storageOrphanDryRun(ctx *gin.Context, required bool) (bool, bool) {
	query, err := url.ParseQuery(ctx.Request.URL.RawQuery)
	if err != nil || (required || len(query) != 0) && (len(query) != 1 || len(query["dryRun"]) != 1) {
		BadRequest(ctx, "expected a single dryRun query parameter")
		return false, false
	}
	if !query.Has("dryRun") {
		return false, true
	}
	dryRun, err := strconv.ParseBool(query.Get("dryRun"))
	if err != nil {
		BadRequest(ctx, "dryRun must be boolean")
		return false, false
	}
	MarkDryRunHeader(ctx, dryRun)
	return dryRun, true
}
