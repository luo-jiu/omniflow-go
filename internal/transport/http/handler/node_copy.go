package handler

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"omniflow-go/internal/usecase"
)

const nodeCopyWriteTimeout = usecase.NodeCopyTimeout + 5*time.Second

// CopyNode 将节点复制到指定资料库和父目录，目录必须显式允许递归。
func (h *NodeHandler) CopyNode(ctx *gin.Context) {
	var uri nodeURI
	if !BindURI(ctx, &uri) {
		return
	}
	dryRun, ok := QueryBool(ctx, false, "dryRun", "dry_run")
	if !ok {
		return
	}
	MarkDryRunHeader(ctx, dryRun)
	var req struct {
		OperationID     string  `json:"operationId" binding:"omitempty,uuid"`
		LibraryID       uint64  `json:"libraryId" binding:"required"`
		TargetLibraryID *uint64 `json:"targetLibraryId" binding:"omitempty,gt=0"`
		ParentID        uint64  `json:"parentId" binding:"required"`
		Name            string  `json:"name"`
		Recursive       bool    `json:"recursive"`
		ConflictPolicy  string  `json:"conflictPolicy" binding:"omitempty,oneof=error auto_rename"`
	}
	if !BindJSON(ctx, &req) {
		return
	}
	if h.nodeUseCase == nil {
		InternalError(ctx, "node service not configured")
		return
	}
	targetLibraryID := req.LibraryID
	if req.TargetLibraryID != nil {
		targetLibraryID = *req.TargetLibraryID
	}
	cmd := usecase.CopyNodeCommand{
		Actor: actorFromContext(ctx), NodeID: uri.NodeID, LibraryID: req.LibraryID,
		TargetLibraryID: targetLibraryID,
		ParentID:        req.ParentID, Name: req.Name, Recursive: req.Recursive,
		ConflictPolicy: usecase.NodeNameConflictPolicy(req.ConflictPolicy), DryRun: dryRun,
	}
	if req.OperationID != "" && !dryRun {
		task, err := h.nodeUseCase.StartCopyTask(ctx.Request.Context(), cmd, req.OperationID)
		if err != nil {
			HandleUseCaseError(ctx, err)
			return
		}
		Success(ctx, task)
		return
	}
	// 只延长本次响应的写入期限。普通请求继续使用服务器的默认值。
	if err := http.NewResponseController(ctx.Writer).SetWriteDeadline(time.Now().Add(nodeCopyWriteTimeout)); err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	result, err := h.nodeUseCase.Copy(ctx.Request.Context(), cmd)
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	Success(ctx, result)
}

// GetCopyTask 返回当前身份的一项复制操作和最终回执。
func (h *NodeHandler) GetCopyTask(ctx *gin.Context) {
	task, err := h.nodeUseCase.CopyTask(ctx.Request.Context(), actorFromContext(ctx), ctx.Param("operationId"))
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	Success(ctx, task)
}

// ListCopyTasks 列出当前身份可读取的最近复制操作。
func (h *NodeHandler) ListCopyTasks(ctx *gin.Context) {
	visible, ok := QueryBool(ctx, false, "visibleOnly")
	if !ok {
		return
	}
	tasks, err := h.nodeUseCase.CopyTasks(ctx.Request.Context(), actorFromContext(ctx), visible)
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	Success(ctx, tasks)
}
