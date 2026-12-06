package handler

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"omniflow-go/internal/usecase"
)

// CleanupMountedStorage 按预演计划清理核对目录，并按指定存储处理原件。
func (h *DirectoryHandler) CleanupMountedStorage(ctx *gin.Context) {
	ctx.Header("Cache-Control", "private, no-store")
	var uri struct {
		LibraryID uint64 `uri:"libraryId" binding:"required"`
	}
	if !BindURI(ctx, &uri) {
		return
	}
	dryRun, ok := storageOrphanDryRun(ctx, true)
	if !ok {
		return
	}
	var req struct {
		FolderID        uint64 `json:"folderId"`
		DeleteBytesFrom string `json:"deleteBytesFrom"`
		KeepBytesFrom   string `json:"keepBytesFrom"`
		Plan            string `json:"plan"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil || decoder.Decode(new(any)) != io.EOF {
		BadRequest(ctx, "invalid cleanup request")
		return
	}
	if req.FolderID == 0 || strings.TrimSpace(req.DeleteBytesFrom) == "" || strings.TrimSpace(req.KeepBytesFrom) == "" ||
		strings.EqualFold(strings.TrimSpace(req.DeleteBytesFrom), strings.TrimSpace(req.KeepBytesFrom)) {
		BadRequest(ctx, "folderId and two distinct storage aliases are required")
		return
	}
	_, planErr := hex.DecodeString(req.Plan)
	if dryRun && req.Plan != "" || !dryRun && (len(req.Plan) != 64 || planErr != nil || strings.ToLower(req.Plan) != req.Plan) {
		BadRequest(ctx, "execution requires the plan returned by a preview")
		return
	}
	if h.directoryUseCase == nil {
		InternalError(ctx, "directory service not configured")
		return
	}
	if err := http.NewResponseController(ctx.Writer).SetWriteDeadline(time.Now().Add(usecase.MountedStorageCleanupTimeout + 5*time.Second)); err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	result, err := h.directoryUseCase.CleanupMountedStorage(ctx.Request.Context(), usecase.MountedStorageCleanupCommand{
		Actor: actorFromContext(ctx), LibraryID: uri.LibraryID, FolderID: req.FolderID, DeleteBytesFrom: req.DeleteBytesFrom,
		KeepBytesFrom: req.KeepBytesFrom, DryRun: dryRun, Plan: req.Plan,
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
