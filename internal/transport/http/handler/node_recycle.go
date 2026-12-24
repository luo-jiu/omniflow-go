package handler

import (
	"omniflow-go/internal/usecase"

	"github.com/gin-gonic/gin"
)

// GetRecycleBinItems 获取资料库回收站顶层条目。
func (h *NodeHandler) GetRecycleBinItems(ctx *gin.Context) {
	var uri libraryRootURI
	if !BindURI(ctx, &uri) {
		return
	}

	if h.nodeUseCase == nil {
		InternalError(ctx, "node service not configured")
		return
	}

	items, err := h.nodeUseCase.GetRecycleBinItems(ctx.Request.Context(), actorFromContext(ctx), uri.LibraryID)
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	Success(ctx, items)
}

// ClearRecycleBin 清空资料库回收站顶层条目。
func (h *NodeHandler) ClearRecycleBin(ctx *gin.Context) {
	dryRun, ok := QueryBool(ctx, false, "dryRun", "dry_run")
	if !ok {
		return
	}
	MarkDryRunHeader(ctx, dryRun)

	var uri libraryRootURI
	if !BindURI(ctx, &uri) {
		return
	}

	if h.nodeUseCase == nil {
		InternalError(ctx, "node service not configured")
		return
	}

	clearedCount, err := h.nodeUseCase.ClearRecycleBin(ctx.Request.Context(), usecase.ClearRecycleBinCommand{
		Actor:     actorFromContext(ctx),
		LibraryID: uri.LibraryID,
		DryRun:    dryRun,
	})
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	Success(ctx, gin.H{"clearedCount": clearedCount})
}

// RestoreNodeAndChildren 从回收站恢复节点及其后代。
func (h *NodeHandler) RestoreNodeAndChildren(ctx *gin.Context) {
	dryRun, ok := QueryBool(ctx, false, "dryRun", "dry_run")
	if !ok {
		return
	}
	MarkDryRunHeader(ctx, dryRun)

	var uri deleteNodeURI
	if !BindURI(ctx, &uri) {
		return
	}

	if h.nodeUseCase == nil {
		InternalError(ctx, "node service not configured")
		return
	}

	ok, err := h.nodeUseCase.RestoreNodeAndChildren(ctx.Request.Context(), usecase.RestoreNodeTreeCommand{
		Actor:     actorFromContext(ctx),
		LibraryID: uri.LibraryID,
		NodeID:    uri.NodeID,
		DryRun:    dryRun,
	})
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	Success(ctx, ok)
}

// HardDeleteNodeAndChildren 彻底删除回收站中的节点及其后代。
func (h *NodeHandler) HardDeleteNodeAndChildren(ctx *gin.Context) {
	dryRun, ok := QueryBool(ctx, false, "dryRun", "dry_run")
	if !ok {
		return
	}
	MarkDryRunHeader(ctx, dryRun)

	var uri deleteNodeURI
	if !BindURI(ctx, &uri) {
		return
	}

	if h.nodeUseCase == nil {
		InternalError(ctx, "node service not configured")
		return
	}

	ok, err := h.nodeUseCase.HardDeleteNodeAndChildren(ctx.Request.Context(), usecase.HardDeleteNodeTreeCommand{
		Actor:     actorFromContext(ctx),
		LibraryID: uri.LibraryID,
		NodeID:    uri.NodeID,
		DryRun:    dryRun,
	})
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	Success(ctx, ok)
}
