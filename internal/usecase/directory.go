package usecase

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"strings"
	"time"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/audit"
	"omniflow-go/internal/authz"
	domainnode "omniflow-go/internal/domain/node"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/storage"
	"omniflow-go/internal/thumbnail"

	"github.com/google/uuid"
	"github.com/samber/lo"
)

type GetFileLinkQuery struct {
	Actor     actor.Actor
	LibraryID uint64
	NodeID    uint64
	Expiry    time.Duration
}

type BatchGetFileLinksQuery struct {
	Actor     actor.Actor
	LibraryID uint64
	NodeIDs   []uint64
	Expiry    time.Duration
}

type BatchFileLinkItem struct {
	NodeID uint64 `json:"nodeId"`
	URL    string `json:"url"`
}

type UpdateFileContentCommand struct {
	ExpectedStorageKey *string
	Actor              actor.Actor
	LibraryID          uint64
	NodeID             uint64
	FileSize           int64
	ContentType        string
	StorageProvider    string
	Content            io.Reader
	DryRun             bool
}

type DirectoryUseCase struct {
	nodes      *NodeUseCase
	registry   *storage.StorageRegistry
	authorizer authz.Authorizer
	auditLog   audit.Sink
	thumbnails *thumbnail.Cache
}

const defaultUploadContentType = "application/octet-stream"

func NewDirectoryUseCase(
	nodes *NodeUseCase,
	registry *storage.StorageRegistry,
	authorizer authz.Authorizer,
	auditLog audit.Sink,
) *DirectoryUseCase {
	return &DirectoryUseCase{
		nodes:      nodes,
		registry:   registry,
		authorizer: authorizer,
		auditLog:   auditLog,
		thumbnails: thumbnail.NewCache(),
	}
}

func extractUploadBaseName(fileName string) string {
	normalized := strings.ReplaceAll(fileName, "\\", "/")
	base := path.Base(normalized)
	if base == "." || base == "/" {
		return fileName
	}
	return base
}

// GetFileContentToken 颁发单个文件节点的临时读取凭证。
func (u *DirectoryUseCase) GetFileContentToken(ctx context.Context, query GetFileLinkQuery) (string, error) {
	if query.LibraryID == 0 || query.NodeID == 0 {
		slog.WarnContext(ctx, "directory.link.invalid_argument",
			"library_id", query.LibraryID,
			"node_id", query.NodeID,
		)
		return "", fmt.Errorf("%w: library id and node id are required", ErrInvalidArgument)
	}
	if u.registry == nil {
		return "", fmt.Errorf("%w: object storage not configured", ErrInvalidArgument)
	}
	version, err := u.authorizeFileContent(ctx, query.Actor, query.LibraryID)
	if err != nil {
		return "", err
	}

	node, err := u.nodes.findNodeView(ctx, query.NodeID, query.LibraryID)
	if err != nil {
		return "", err
	}
	if node.Type != domainnode.TypeFile {
		return "", fmt.Errorf("%w: node is not a file", ErrInvalidArgument)
	}
	if strings.TrimSpace(node.StorageKey) == "" {
		return "", ErrNotFound
	}

	providerAlias, providerErr := u.nodes.GetFileStorageProvider(ctx, query.NodeID, query.LibraryID)
	if providerErr != nil {
		return "", fmt.Errorf("resolve storage provider for node %d: %w", query.NodeID, providerErr)
	}
	if _, storeErr := u.registry.Get(providerAlias); storeErr != nil {
		return "", fmt.Errorf("storage provider %q not available: %w", providerAlias, storeErr)
	}

	token, err := sealDirectoryContent(directoryContentClaim{
		Actor: query.Actor, Proof: authz.LibraryUnlockProof(ctx), LibraryID: query.LibraryID,
		NodeID: query.NodeID, Version: version, ExpiresAt: directoryContentExpiry(query.Expiry),
		ObjectIdentity: directoryObjectIdentity(providerAlias, node.StorageKey),
	})
	if err != nil {
		return "", err
	}

	_ = u.writeAudit(ctx, query.Actor, "directory.presigned_url", true, map[string]any{
		"library_id": query.LibraryID,
		"node_id":    query.NodeID,
	})
	slog.DebugContext(ctx, "directory.link.generated",
		"library_id", query.LibraryID,
		"node_id", query.NodeID,
	)
	return token, nil
}

// BatchGetFileContentTokens 批量颁发文件节点临时读取凭证，保留现有结果格式。
func (u *DirectoryUseCase) BatchGetFileContentTokens(
	ctx context.Context,
	query BatchGetFileLinksQuery,
) ([]BatchFileLinkItem, error) {
	if query.LibraryID == 0 {
		slog.WarnContext(ctx, "directory.links.batch.invalid_argument", "library_id", query.LibraryID)
		return []BatchFileLinkItem{}, fmt.Errorf("%w: library id is required", ErrInvalidArgument)
	}
	if len(query.NodeIDs) == 0 {
		return []BatchFileLinkItem{}, nil
	}
	if u.registry == nil {
		return []BatchFileLinkItem{}, fmt.Errorf("%w: object storage not configured", ErrInvalidArgument)
	}

	nodeIDs := normalizePositiveNodeIDs(query.NodeIDs)
	if len(nodeIDs) == 0 {
		return []BatchFileLinkItem{}, nil
	}

	version, err := u.authorizeFileContent(ctx, query.Actor, query.LibraryID)
	if err != nil {
		return nil, err
	}
	storageInfos, err := u.nodes.listFileStorageInfo(ctx, query.LibraryID, nodeIDs)
	if err != nil {
		return nil, err
	}
	if len(storageInfos) == 0 {
		return []BatchFileLinkItem{}, nil
	}

	result := make([]BatchFileLinkItem, 0, len(storageInfos))
	expiresAt := directoryContentExpiry(query.Expiry)
	proof := authz.LibraryUnlockProof(ctx)
	for _, info := range storageInfos {
		if strings.TrimSpace(info.StorageKey) == "" {
			continue
		}
		if _, storeErr := u.registry.Get(info.ProviderAlias); storeErr != nil {
			slog.WarnContext(ctx, "directory.links.batch.provider_unavailable",
				"node_id", info.NodeID,
				"provider", info.ProviderAlias,
				"error", storeErr,
			)
			continue
		}
		url, urlErr := sealDirectoryContent(directoryContentClaim{
			Actor: query.Actor, Proof: proof, LibraryID: query.LibraryID,
			NodeID: info.NodeID, Version: version, ExpiresAt: expiresAt,
			ObjectIdentity: directoryObjectIdentity(info.ProviderAlias, info.StorageKey),
		})
		if urlErr != nil {
			slog.WarnContext(ctx, "directory.links.batch.presigned_url_failed",
				"node_id", info.NodeID,
				"provider", info.ProviderAlias,
				"error", urlErr,
			)
			continue
		}
		result = append(result, BatchFileLinkItem{
			NodeID: info.NodeID,
			URL:    url,
		})
	}
	slog.DebugContext(ctx, "directory.links.batch.generated",
		"library_id", query.LibraryID,
		"requested_count", len(nodeIDs),
		"result_count", len(result),
	)
	return result, nil
}

var (
	errFileContentChanged        = newClientMessageError(errors.Join(ErrConflict, repository.ErrConflict), "file content changed; read the file again")
	errFileContentReceiptUnknown = errors.New("file content receipt unavailable; check the current version")
)

// UpdateFileContent 按节点 ID 原地替换文件内容，保留节点身份和目录位置。
func (u *DirectoryUseCase) UpdateFileContent(
	ctx context.Context,
	cmd UpdateFileContentCommand,
) (domainnode.Node, error) {
	if cmd.LibraryID == 0 || cmd.NodeID == 0 || cmd.Content == nil {
		return domainnode.Node{}, fmt.Errorf("%w: library id, node id and content are required", ErrInvalidArgument)
	}
	if cmd.FileSize < 0 {
		return domainnode.Node{}, fmt.Errorf("%w: file size must be >= 0", ErrInvalidArgument)
	}
	if u.registry == nil {
		return domainnode.Node{}, fmt.Errorf("%w: object storage not configured", ErrInvalidArgument)
	}
	if u.nodes == nil {
		return domainnode.Node{}, errNodeRepositoryNotConfigured
	}

	node, err := u.nodes.GetNodeDetail(ctx, cmd.Actor, cmd.NodeID)
	if err != nil {
		return domainnode.Node{}, err
	}
	if node.LibraryID != cmd.LibraryID {
		return domainnode.Node{}, fmt.Errorf(
			"%w: node %d is not in library %d",
			ErrInvalidArgument,
			cmd.NodeID,
			cmd.LibraryID,
		)
	}
	if node.Type != domainnode.TypeFile {
		return domainnode.Node{}, fmt.Errorf("%w: node is not a file", ErrInvalidArgument)
	}
	if err := u.nodes.AuthorizeMutation(ctx, cmd.Actor, cmd.LibraryID); err != nil {
		return domainnode.Node{}, err
	}
	if cmd.ExpectedStorageKey != nil && node.StorageKey != *cmd.ExpectedStorageKey {
		return domainnode.Node{}, errFileContentChanged
	}

	extWithDot := ""
	if ext := strings.TrimSpace(node.Ext); ext != "" {
		extWithDot = "." + strings.TrimPrefix(ext, ".")
	}
	contentType := resolveDirectUploadContentType(cmd.ContentType, extWithDot)

	var store storage.ObjectStorage
	var providerAlias string
	if strings.TrimSpace(node.StorageKey) == "" {
		if overrideProvider := strings.TrimSpace(cmd.StorageProvider); overrideProvider != "" {
			store, err = u.registry.Get(overrideProvider)
			if err != nil {
				return domainnode.Node{}, fmt.Errorf(
					"%w: storage provider %q: %v",
					ErrInvalidArgument,
					overrideProvider,
					err,
				)
			}
			providerAlias = overrideProvider
			if _, canonicalAlias, ok := u.registry.ProviderConfigByAlias(overrideProvider); ok {
				providerAlias = canonicalAlias
			}
		} else {
			ext := strings.TrimPrefix(extWithDot, ".")
			store, providerAlias, err = u.registry.Resolve(cmd.FileSize, ext, contentType)
			if err != nil {
				return domainnode.Node{}, err
			}
		}
	} else {
		providerAlias, err = u.nodes.GetFileStorageProvider(ctx, cmd.NodeID, cmd.LibraryID)
		if err != nil {
			return domainnode.Node{}, fmt.Errorf("resolve storage provider for node %d: %w", cmd.NodeID, err)
		}
		store, err = u.registry.Get(providerAlias)
		if err != nil {
			return domainnode.Node{}, fmt.Errorf("storage provider %q not available: %w", providerAlias, err)
		}
	}

	if cmd.DryRun {
		_ = u.writeAudit(ctx, cmd.Actor, "directory.file_content.update", true, map[string]any{
			"library_id": cmd.LibraryID,
			"node_id":    cmd.NodeID,
			"size":       cmd.FileSize,
			"mime_type":  contentType,
			"mode":       resolveMutationMode(cmd.DryRun),
			"dry_run":    cmd.DryRun,
		})
		return node, nil
	}

	newStorageKey := fmt.Sprintf("libraries/%d/%s%s", cmd.LibraryID, uuid.NewString(), extWithDot)
	if err := store.Upload(ctx, newStorageKey, cmd.Content, cmd.FileSize, contentType); err != nil {
		return domainnode.Node{}, err
	}

	oldKey, err := u.nodes.ReplaceFileStorage(ctx, cmd.NodeID, cmd.LibraryID, repository.ReplaceFileStorageInput{
		// 上传期间存储迁移可能切走源文件；提交时核对实际选择存储时的版本。
		ExpectedStorageKey: &node.StorageKey,
		NewObjectKey:       newStorageKey,
		NewFileSize:        cmd.FileSize,
		NewContentType:     contentType,
		NewProvider:        providerAlias,
		NewBucket:          store.Bucket(),
	})
	if err != nil {
		// 提交回执丢失时，新对象可能已被引用，不能立即删除。
		if !errors.Is(err, errFileStorageCommitUnknown) {
			_ = store.Delete(ctx, newStorageKey)
			if cmd.ExpectedStorageKey != nil && errors.Is(err, repository.ErrConflict) {
				return domainnode.Node{}, errFileContentChanged
			}
		}
		return domainnode.Node{}, fmt.Errorf("replace file storage: %w", err)
	}

	if oldKey != "" && oldKey != newStorageKey {
		_ = store.Delete(ctx, oldKey)
	}

	// 存储绑定已经提交。即使随后读取失败，也只记录这次实际发生的写入。
	_ = u.writeAudit(ctx, cmd.Actor, "directory.file_content.update", true, map[string]any{
		"library_id":      cmd.LibraryID,
		"node_id":         cmd.NodeID,
		"new_storage_key": newStorageKey,
		"old_storage_key": oldKey,
		"size":            cmd.FileSize,
		"mime_type":       contentType,
		"mode":            resolveMutationMode(cmd.DryRun),
		"dry_run":         cmd.DryRun,
	})
	slog.InfoContext(ctx, "directory.file_content.update.completed",
		"library_id", cmd.LibraryID,
		"node_id", cmd.NodeID,
		"size", cmd.FileSize,
	)
	updated, err := u.nodes.findNodeView(ctx, cmd.NodeID, cmd.LibraryID)
	// 另一窗口可能已替换或删除本次版本。不能用表示未提交的 409/404，也不能清理新对象。
	if cmd.ExpectedStorageKey != nil && (err != nil || updated.StorageKey != newStorageKey) {
		return domainnode.Node{}, errFileContentReceiptUnknown
	}
	return updated, err
}

func normalizePositiveNodeIDs(nodeIDs []uint64) []uint64 {
	return lo.Uniq(lo.Filter(nodeIDs, func(nodeID uint64, _ int) bool {
		return nodeID > 0
	}))
}

func (u *DirectoryUseCase) authorize(ctx context.Context, principal actor.Actor, libraryID uint64, action authz.Action) error {
	if u.authorizer == nil {
		return nil
	}
	return u.authorizer.Authorize(ctx, principal, authz.Resource{
		Kind: "library",
		ID:   fmt.Sprintf("%d", libraryID),
	}, action)
}

func (u *DirectoryUseCase) writeAudit(ctx context.Context, principal actor.Actor, action string, success bool, metadata map[string]any) error {
	if u.auditLog == nil {
		return nil
	}
	return u.auditLog.Write(ctx, audit.Event{
		Actor:      principal,
		Action:     action,
		Resource:   "directory",
		Success:    success,
		OccurredAt: time.Now().UTC(),
		Metadata:   metadata,
	})
}
