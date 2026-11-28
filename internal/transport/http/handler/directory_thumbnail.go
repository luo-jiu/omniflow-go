package handler

import (
	"errors"
	"net/http"

	"omniflow-go/internal/thumbnail"
	"omniflow-go/internal/usecase"

	"github.com/gin-gonic/gin"
)

type fileThumbnailURI struct {
	NodeID    uint64 `uri:"nodeId" binding:"required"`
	LibraryID uint64 `uri:"libraryId" binding:"required"`
}

type fileThumbnailQuery struct {
	Variant thumbnail.Variant `form:"variant"`
}

// GetFileThumbnail 返回授权节点的缩略图。
func (h *DirectoryHandler) GetFileThumbnail(ctx *gin.Context) {
	ctx.Header("Cache-Control", "private, no-store")
	var uri fileThumbnailURI
	if !BindURI(ctx, &uri) {
		return
	}
	var query fileThumbnailQuery
	if !BindQuery(ctx, &query) {
		return
	}
	if h.directoryUseCase == nil {
		InternalError(ctx, "directory service not configured")
		return
	}
	image, err := h.directoryUseCase.GetFileThumbnail(ctx.Request.Context(), usecase.GetFileThumbnailQuery{
		Actor:     actorFromContext(ctx),
		LibraryID: uri.LibraryID,
		NodeID:    uri.NodeID,
		Variant:   query.Variant,
	})
	switch {
	case errors.Is(err, usecase.ErrThumbnailUnsupported):
		respond(ctx, http.StatusUnsupportedMediaType, ClientErrorCode, "unsupported thumbnail source", nil)
	case errors.Is(err, usecase.ErrThumbnailTooLarge):
		respond(ctx, http.StatusRequestEntityTooLarge, ClientErrorCode, "thumbnail source too large", nil)
	case errors.Is(err, usecase.ErrThumbnailUnavailable):
		respond(ctx, http.StatusServiceUnavailable, ServiceErrorCode, "thumbnail temporarily unavailable", nil)
	case err != nil:
		HandleUseCaseError(ctx, err)
	default:
		ctx.Header("X-Content-Type-Options", "nosniff")
		if query.Variant == thumbnail.VariantCover {
			ctx.Header("X-Thumbnail-Variant", string(query.Variant))
		}
		ctx.Data(http.StatusOK, image.ContentType, image.Bytes)
	}
}
