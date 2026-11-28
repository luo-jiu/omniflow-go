package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	domainnode "omniflow-go/internal/domain/node"
	"omniflow-go/internal/thumbnail"
)

var (
	// ErrThumbnailUnsupported 表示节点内容不能生成受支持的图片缩略图。
	ErrThumbnailUnsupported = thumbnail.ErrUnsupported
	// ErrThumbnailTooLarge 表示原件超出缩略图生成的资源预算。
	ErrThumbnailTooLarge = thumbnail.ErrTooLarge
	// ErrThumbnailUnavailable 表示本次无法读取原件或取得生成资源。
	ErrThumbnailUnavailable = errors.New("thumbnail temporarily unavailable")
)

// GetFileThumbnailQuery 指定请求者、资料库节点及缩略图规格。
type GetFileThumbnailQuery struct {
	Actor     actor.Actor
	LibraryID uint64
	NodeID    uint64
	Variant   thumbnail.Variant
}

// GetFileThumbnail 校验当前资料库读权限，并按对象版本读取或生成缩略图。
func (u *DirectoryUseCase) GetFileThumbnail(
	ctx context.Context,
	query GetFileThumbnailQuery,
) (thumbnail.Rendition, error) {
	if query.LibraryID == 0 || query.NodeID == 0 {
		return thumbnail.Rendition{}, fmt.Errorf("%w: library id and node id are required", ErrInvalidArgument)
	}
	if err := u.authorize(ctx, query.Actor, query.LibraryID, authz.ActionRead); err != nil {
		return thumbnail.Rendition{}, err
	}
	variant := query.Variant
	switch variant {
	case "":
		variant = thumbnail.VariantGrid
	case thumbnail.VariantGrid, thumbnail.VariantCover:
	default:
		return thumbnail.Rendition{}, fmt.Errorf("%w: variant must be grid or cover", ErrInvalidArgument)
	}
	if u.nodes == nil || u.registry == nil || u.thumbnails == nil {
		return thumbnail.Rendition{}, ErrThumbnailUnavailable
	}
	if err := u.nodes.ensureNodesConfigured(); err != nil {
		return thumbnail.Rendition{}, err
	}
	node, err := u.nodes.findNodeView(ctx, query.NodeID, query.LibraryID)
	if err != nil {
		return thumbnail.Rendition{}, err
	}
	if node.Type != domainnode.TypeFile {
		return thumbnail.Rendition{}, ErrThumbnailUnsupported
	}
	if strings.TrimSpace(node.StorageKey) == "" {
		return thumbnail.Rendition{}, ErrNotFound
	}
	if node.FileSize > thumbnail.MaxSourceBytes {
		return thumbnail.Rendition{}, ErrThumbnailTooLarge
	}
	key := thumbnail.Key{
		LibraryID: query.LibraryID, NodeID: query.NodeID, Provider: node.StorageProvider,
		Bucket: node.StorageBucket, StorageKey: node.StorageKey, Variant: variant,
	}
	rendered, err := u.thumbnails.Get(ctx, key, func(workCtx context.Context) (thumbnail.Rendition, error) {
		store, err := u.registry.Get(node.StorageProvider)
		if err != nil {
			return thumbnail.Rendition{}, err
		}
		source, metadata, err := store.GetObject(workCtx, node.StorageKey)
		if err != nil {
			return thumbnail.Rendition{}, err
		}
		defer source.Close()
		if metadata.Size > thumbnail.MaxSourceBytes {
			return thumbnail.Rendition{}, ErrThumbnailTooLarge
		}
		return thumbnail.Generate(workCtx, source, variant)
	})
	if err == nil || errors.Is(err, ErrThumbnailUnsupported) || errors.Is(err, ErrThumbnailTooLarge) {
		return rendered, err
	}
	if !errors.Is(err, thumbnail.ErrBusy) && !errors.Is(err, context.Canceled) {
		slog.WarnContext(ctx, "directory.thumbnail.unavailable", "library_id", query.LibraryID, "node_id", query.NodeID)
	}
	return thumbnail.Rendition{}, ErrThumbnailUnavailable
}
