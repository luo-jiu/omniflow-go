package handler

import (
	"encoding/json"
	"io"

	"omniflow-go/internal/usecase"

	"github.com/gin-gonic/gin"
)

// SortChildren 按指定字段一次性重排目录的全部直接子项或连续选区。
func (h *NodeHandler) SortChildren(ctx *gin.Context) {
	dryRun, ok := QueryBool(ctx, false, "dryRun", "dry_run")
	if !ok {
		return
	}
	MarkDryRunHeader(ctx, dryRun)
	var uri nodeURI
	if !BindURI(ctx, &uri) {
		return
	}
	var req struct {
		LibraryID uint64          `json:"libraryId"`
		By        string          `json:"by"`
		Direction string          `json:"direction"`
		NodeIDs   json.RawMessage `json:"nodeIds"`
	}
	// 只有明确省略 nodeIds 才允许全目录排序。拼错字段、null 或多段 JSON 均拒绝。
	decoder := json.NewDecoder(ctx.Request.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&req) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		BadRequest(ctx, "invalid sort request")
		return
	}
	var ids []uint64
	if req.NodeIDs != nil && (json.Unmarshal(req.NodeIDs, &ids) != nil || ids == nil) {
		BadRequest(ctx, "nodeIds must be an array")
		return
	}
	if h.nodeUseCase == nil {
		InternalError(ctx, "node service not configured")
		return
	}
	result, err := h.nodeUseCase.SortChildren(ctx.Request.Context(), usecase.SortChildrenCommand{
		Actor: actorFromContext(ctx), LibraryID: req.LibraryID, ParentID: uri.NodeID,
		By: req.By, Direction: req.Direction, NodeIDs: ids, DryRun: dryRun,
	})
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	Success(ctx, result)
}
