package handler

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"omniflow-go/internal/usecase"

	"github.com/gin-gonic/gin"
)

// UpdateNode 更新节点元数据标记。
func (h *NodeHandler) UpdateNode(ctx *gin.Context) {
	dryRun, ok := QueryBool(ctx, false, "dryRun", "dry_run")
	if !ok {
		return
	}
	MarkDryRunHeader(ctx, dryRun)

	var uri nodeURI
	if !BindURI(ctx, &uri) {
		return
	}

	var req updateNodeRequest
	if !BindJSON(ctx, &req) {
		return
	}

	if h.nodeUseCase == nil {
		InternalError(ctx, "node service not configured")
		return
	}

	var builtInPtr *string
	if req.BuiltInType != nil {
		trimmed := strings.TrimSpace(*req.BuiltInType)
		builtInPtr = &trimmed
	}

	libraryID := uint64(0)
	if req.LibraryID != nil {
		libraryID = *req.LibraryID
	}
	if err := h.nodeUseCase.Update(ctx.Request.Context(), uri.NodeID, usecase.UpdateNodeCommand{
		Actor:             actorFromContext(ctx),
		LibraryID:         libraryID,
		ExpectedUpdatedAt: req.ExpectedUpdatedAt,
		RequireDirectory:  req.RequireDirectory,
		BuiltInType:       builtInPtr,
		ArchiveMode:       req.ArchiveMode,
		ViewMeta:          req.ViewMeta,
		DryRun:            dryRun,
	}); err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	SuccessNoDataWithDryRun(ctx, dryRun)
}

// Rename 在同级目录下重命名节点。
func (h *NodeHandler) Rename(ctx *gin.Context) {
	dryRun, ok := QueryBool(ctx, false, "dryRun", "dry_run")
	if !ok {
		return
	}
	MarkDryRunHeader(ctx, dryRun)

	var uri nodeURI
	if !BindURI(ctx, &uri) {
		return
	}

	var req renameNodeRequest
	if !BindJSON(ctx, &req) {
		return
	}
	if !RequireNonEmpty(ctx, strings.TrimSpace(req.Name), "name") {
		return
	}

	if h.nodeUseCase == nil {
		InternalError(ctx, "node service not configured")
		return
	}

	if err := h.nodeUseCase.Rename(ctx.Request.Context(), uri.NodeID, usecase.RenameNodeCommand{
		Actor:  actorFromContext(ctx),
		Name:   req.Name,
		Ext:    req.Ext,
		DryRun: dryRun,
	}); err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	SuccessNoData(ctx)
}

// ReorderNode 与 Java 保持一致：当前为兼容保留接口（空实现）。
func (h *NodeHandler) ReorderNode(ctx *gin.Context) {
	slog.DebugContext(ctx.Request.Context(), "node.reorder.compat_noop")
	SuccessNoData(ctx)
}

// MoveNodesBatch 批量移动节点（单节点移动也走该接口）。
func (h *NodeHandler) MoveNodesBatch(ctx *gin.Context) {
	dryRun, ok := QueryBool(ctx, false, "dryRun", "dry_run")
	if !ok {
		return
	}
	MarkDryRunHeader(ctx, dryRun)

	var req moveNodesBatchRequest
	if !BindJSON(ctx, &req) {
		return
	}
	if len(req.Items) == 0 {
		BadRequest(ctx, "items is required")
		return
	}

	if h.nodeUseCase == nil {
		InternalError(ctx, "node service not configured")
		return
	}

	items := make([]usecase.MoveNodeBatchItemCommand, 0, len(req.Items))
	for _, item := range req.Items {
		items = append(items, usecase.MoveNodeBatchItemCommand{
			NodeID: item.NodeID,
			Name:   item.Name,
		})
	}

	var targetLibraryID uint64
	if req.TargetLibraryID != nil {
		targetLibraryID = *req.TargetLibraryID
	}
	if targetLibraryID != 0 && targetLibraryID != req.LibraryID {
		if err := http.NewResponseController(ctx.Writer).SetWriteDeadline(time.Now().Add(usecase.CrossLibraryMoveTimeout + 5*time.Second)); err != nil {
			HandleUseCaseError(ctx, err)
			return
		}
	}
	result, err := h.nodeUseCase.MoveBatch(ctx.Request.Context(), usecase.MoveNodeBatchCommand{
		Actor:           actorFromContext(ctx),
		LibraryID:       req.LibraryID,
		TargetLibraryID: targetLibraryID,
		NewParentID:     req.NewParentID,
		BeforeNodeID:    req.BeforeNodeID,
		Items:           items,
		DryRun:          dryRun,
	})
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	Success(ctx, result)
}

// SortComicChildrenByName 对支持名称排序的内置类型目录直接子节点按名称重排。
func (h *NodeHandler) SortComicChildrenByName(ctx *gin.Context) {
	var uri nodeURI
	if !BindURI(ctx, &uri) {
		return
	}

	if h.nodeUseCase == nil {
		InternalError(ctx, "node service not configured")
		return
	}

	if err := h.nodeUseCase.SortComicChildrenByName(ctx.Request.Context(), usecase.SortComicChildrenCommand{
		Actor:  actorFromContext(ctx),
		NodeID: uri.NodeID,
	}); err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	SuccessNoData(ctx)
}

// BatchSetArchiveChildrenBuiltInType 将归档目录的第一代子目录批量设置为父目录内置类型。
func (h *NodeHandler) BatchSetArchiveChildrenBuiltInType(ctx *gin.Context) {
	var uri nodeURI
	if !BindURI(ctx, &uri) {
		return
	}

	if h.nodeUseCase == nil {
		InternalError(ctx, "node service not configured")
		return
	}

	result, err := h.nodeUseCase.BatchSetArchiveChildrenBuiltInType(
		ctx.Request.Context(),
		usecase.BatchSetArchiveChildrenBuiltInTypeCommand{
			Actor:  actorFromContext(ctx),
			NodeID: uri.NodeID,
		},
	)
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	Success(ctx, result)
}

// DeleteNodeAndChildren 删除指定祖先节点及其子树。
func (h *NodeHandler) DeleteNodeAndChildren(ctx *gin.Context) {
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

	ok, err := h.nodeUseCase.DeleteNodeAndChildren(ctx.Request.Context(), usecase.DeleteNodeTreeCommand{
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
