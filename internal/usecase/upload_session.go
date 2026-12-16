package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"path"
	"strings"
	"time"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/audit"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/config"
	domainnode "omniflow-go/internal/domain/node"
	domainsession "omniflow-go/internal/domain/uploadsession"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/storage"

	"github.com/google/uuid"
)

// presigned URL 默认 1h；与会话 lease（24h）解耦。
const presignedURLDefaultExpiry = time.Hour

// cleanup 认领必须跨过 janitor 的扫描窗口，避免临界过期时并发清理对象。
const uploadCleanupClaimTTL = 5 * time.Minute

// InitUploadSessionCommand 创建直传会话所需参数。
type InitUploadSessionCommand struct {
	Actor     actor.Actor
	LibraryID uint64
	ParentID  uint64
	// StrictParent 要求 complete 始终写入该父目录；普通上传保持兼容默认 false。
	StrictParent    bool
	FileName        string
	FileSize        int64
	Streaming       bool
	ContentType     string
	StorageProvider string
}

// InitUploadSessionResult 是 init 阶段返回给客户端的会话元信息。
// PartSize 仅在 multipart 模式下有意义；single 模式 PartSize == FileSize。
type InitUploadSessionResult struct {
	UploadID   string    `json:"uploadId"`
	StorageKey string    `json:"storageKey"`
	Mode       string    `json:"mode"`
	PartSize   int64     `json:"partSize"`
	TotalParts int       `json:"totalParts"`
	Streaming  bool      `json:"streaming,omitempty"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

// SignUploadPartsCommand 颁发分片预签名 URL 所需参数。
type SignUploadPartsCommand struct {
	Actor       actor.Actor
	UploadID    string
	PartNumbers []int
	Expiry      time.Duration
}

// SignedUploadPart 单个分片的预签名 URL。
type SignedUploadPart struct {
	PartNumber int       `json:"partNumber"`
	URL        string    `json:"url"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

// SignUploadPartsResult 颁发结果 + 顺手刷新的会话 lease。
type SignUploadPartsResult struct {
	Parts     []SignedUploadPart `json:"parts"`
	ExpiresAt time.Time          `json:"expiresAt"`
}

// UploadSessionPart 透传 ListParts 的单条分片信息。
type UploadSessionPart struct {
	PartNumber int    `json:"partNumber"`
	ETag       string `json:"etag"`
	Size       int64  `json:"size"`
}

// UploadSessionUseCase 编排直传 MinIO 全链路：init → sign/list/renew → complete/abort。
// 状态持久化在 Postgres upload_sessions 表，多实例就绪、崩溃可恢复。
type UploadSessionUseCase struct {
	repo       *repository.UploadSessionRepository
	tx         repository.Transactor
	nodes      *NodeUseCase
	registry   *storage.StorageRegistry
	authorizer authz.Authorizer
	auditLog   audit.Sink
	cfg        *config.Config
	stopCh     chan struct{}
}

// NewUploadSessionUseCase 仅构造，不启动 janitor。bootstrap 调 NewUploadSessionUseCaseWithJanitor。
func NewUploadSessionUseCase(
	repo *repository.UploadSessionRepository,
	tx repository.Transactor,
	nodes *NodeUseCase,
	registry *storage.StorageRegistry,
	authorizer authz.Authorizer,
	auditLog audit.Sink,
	cfg *config.Config,
) *UploadSessionUseCase {
	return &UploadSessionUseCase{
		repo:       repo,
		tx:         tx,
		nodes:      nodes,
		registry:   registry,
		authorizer: authorizer,
		auditLog:   auditLog,
		cfg:        cfg,
		stopCh:     make(chan struct{}),
	}
}

// NewUploadSessionUseCaseWithJanitor 构造 UC 并启动后台 janitor，返回 stop 钩子。
func NewUploadSessionUseCaseWithJanitor(
	repo *repository.UploadSessionRepository,
	tx repository.Transactor,
	nodes *NodeUseCase,
	registry *storage.StorageRegistry,
	authorizer authz.Authorizer,
	auditLog audit.Sink,
	cfg *config.Config,
) (*UploadSessionUseCase, func()) {
	uc := NewUploadSessionUseCase(repo, tx, nodes, registry, authorizer, auditLog, cfg)
	go uc.runJanitor()
	return uc, func() {
		close(uc.stopCh)
	}
}

// Init 创建会话：权限校验 → 解析 contentType / provider → 生成 storageKey → 模式分流 → 落库。
func (u *UploadSessionUseCase) Init(ctx context.Context, cmd InitUploadSessionCommand) (InitUploadSessionResult, error) {
	if u.repo == nil || u.tx == nil {
		return InitUploadSessionResult{}, fmt.Errorf("%w: upload session repository not configured", ErrInvalidArgument)
	}
	if u.registry == nil {
		return InitUploadSessionResult{}, fmt.Errorf("%w: object storage not configured", ErrInvalidArgument)
	}
	fileName := strings.TrimSpace(cmd.FileName)
	if cmd.LibraryID == 0 || fileName == "" {
		return InitUploadSessionResult{}, fmt.Errorf("%w: library id and file name are required", ErrInvalidArgument)
	}
	var chunkSize int64
	if u.cfg != nil {
		chunkSize = u.cfg.Upload.ChunkSizeBytes
	}
	plan, err := planUploadSession(cmd, chunkSize)
	if err != nil {
		return InitUploadSessionResult{}, err
	}
	if err := u.authorize(ctx, cmd.Actor, cmd.LibraryID, authz.ActionUpload); err != nil {
		return InitUploadSessionResult{}, err
	}
	if cmd.StrictParent {
		if err := u.validateStrictParent(ctx, cmd.Actor, cmd.LibraryID, cmd.ParentID); err != nil {
			return InitUploadSessionResult{}, err
		}
	}

	base := extractUploadBaseName(fileName)
	extWithDot := path.Ext(base)
	ext := strings.TrimPrefix(extWithDot, ".")
	contentType := resolveDirectUploadContentType(cmd.ContentType, extWithDot)

	store, providerAlias, err := u.resolveProvider(cmd.StorageProvider, cmd.FileSize, ext, contentType)
	if err != nil {
		return InitUploadSessionResult{}, err
	}

	storageKey := fmt.Sprintf("libraries/%d/%s%s", cmd.LibraryID, uuid.NewString(), extWithDot)
	var minioUploadID string
	if plan.mode == domainsession.ModeMultipart {
		minioUploadID, err = store.InitiateMultipartUpload(ctx, storageKey, contentType)
		if err != nil {
			return InitUploadSessionResult{}, fmt.Errorf("init multipart: %w", err)
		}
	}

	now := time.Now().UTC()
	expiresAt := now.Add(u.sessionTTL())
	sessionID := uuid.NewString()

	input := domainsession.CreateInput{
		ID:              sessionID,
		LibraryID:       cmd.LibraryID,
		ParentID:        cmd.ParentID,
		StrictParent:    cmd.StrictParent,
		ActorID:         cmd.Actor.ID,
		StorageKey:      storageKey,
		FileName:        fileName,
		FileSize:        cmd.FileSize,
		ContentType:     contentType,
		StorageProvider: providerAlias,
		Mode:            plan.mode,
		MinioUploadID:   minioUploadID,
		PartSize:        plan.partSize,
		ExpiresAt:       expiresAt,
	}
	err = u.tx.WithinTx(ctx, func(txCtx context.Context) error {
		_, createErr := u.repo.Create(txCtx, input)
		return createErr
	})

	if err != nil {
		// 落库失败要回滚 MinIO multipart，避免悬挂会话。
		if plan.mode == domainsession.ModeMultipart {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if cleanupErr := store.AbortMultipartUpload(cleanupCtx, storageKey, minioUploadID); cleanupErr != nil {
				slog.WarnContext(ctx, "upload_session.init.cleanup_failed", "upload_id", sessionID, "error", cleanupErr)
			}
		}
		if errors.Is(err, repository.ErrNotFound) {
			return InitUploadSessionResult{}, ErrNotFound
		}
		return InitUploadSessionResult{}, fmt.Errorf("create upload session: %w", err)
	}

	slog.InfoContext(ctx, "upload_session.init",
		"upload_id", sessionID,
		"library_id", cmd.LibraryID,
		"file_name", fileName,
		"file_size", cmd.FileSize,
		"mode", plan.mode,
		"part_size", plan.partSize,
	)

	return InitUploadSessionResult{
		UploadID:   sessionID,
		StorageKey: storageKey,
		Mode:       plan.mode,
		PartSize:   plan.partSize,
		TotalParts: plan.totalParts,
		Streaming:  cmd.Streaming,
		ExpiresAt:  expiresAt,
	}, nil
}

// validateStrictParent verifies the fixed upload target before any object-store side effect.
func (u *UploadSessionUseCase) validateStrictParent(ctx context.Context, principal actor.Actor, libraryID, parentID uint64) error {
	if parentID == 0 {
		return fmt.Errorf("%w: strict parent requires a directory", ErrInvalidArgument)
	}
	parent, err := u.nodes.GetNodeDetail(ctx, principal, parentID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	if parent.LibraryID != libraryID {
		return ErrNotFound
	}
	if parent.Type != domainnode.TypeDirectory {
		return fmt.Errorf("%w: strict parent must be a directory", ErrInvalidArgument)
	}
	return nil
}

// SignParts 颁发分片预签名 URL，并隐式续约会话 lease。
func (u *UploadSessionUseCase) SignParts(ctx context.Context, cmd SignUploadPartsCommand) (SignUploadPartsResult, error) {
	session, err := u.loadSession(ctx, cmd.Actor, cmd.UploadID)
	if err != nil {
		return SignUploadPartsResult{}, err
	}
	if len(cmd.PartNumbers) == 0 {
		return SignUploadPartsResult{}, fmt.Errorf("%w: partNumbers must not be empty", ErrInvalidArgument)
	}

	total, err := signablePartLimit(session)
	if err != nil {
		return SignUploadPartsResult{}, err
	}
	for _, partNumber := range cmd.PartNumbers {
		if partNumber < 1 || partNumber > total {
			return SignUploadPartsResult{}, fmt.Errorf("%w: part number must be in 1..%d", ErrInvalidArgument, total)
		}
	}
	store, err := u.registry.Get(session.StorageProvider)
	if err != nil {
		return SignUploadPartsResult{}, fmt.Errorf("storage provider %q: %w", session.StorageProvider, err)
	}

	expiry := cmd.Expiry
	if expiry <= 0 {
		expiry = presignedURLDefaultExpiry
	}
	urlExpiresAt := time.Now().UTC().Add(expiry)

	parts := make([]SignedUploadPart, 0, len(cmd.PartNumbers))
	for _, partNumber := range cmd.PartNumbers {
		var (
			signedURL string
			signErr   error
		)
		if session.Mode == domainsession.ModeSingle {
			signedURL, signErr = store.PresignedPutObject(ctx, session.StorageKey, expiry)
		} else {
			signedURL, signErr = store.PresignedUploadPart(ctx, session.StorageKey, session.MinioUploadID, partNumber, expiry)
		}
		if signErr != nil {
			return SignUploadPartsResult{}, fmt.Errorf("presign part %d: %w", partNumber, signErr)
		}
		parts = append(parts, SignedUploadPart{
			PartNumber: partNumber,
			URL:        signedURL,
			ExpiresAt:  urlExpiresAt,
		})
	}

	leaseExpiresAt, err := u.renewLease(ctx, session.ID)
	if err != nil {
		return SignUploadPartsResult{}, err
	}

	return SignUploadPartsResult{
		Parts:     parts,
		ExpiresAt: leaseExpiresAt,
	}, nil
}

// ListParts 透传 MinIO ListParts，断点续传时由客户端比对已完成的 partNumber 跳过重传。
func (u *UploadSessionUseCase) ListParts(ctx context.Context, act actor.Actor, uploadID string) ([]UploadSessionPart, error) {
	session, err := u.loadSession(ctx, act, uploadID)
	if err != nil {
		return nil, err
	}
	if session.Mode == domainsession.ModeSingle {
		// single 模式没有 multipart 分片表，返回空数组让客户端按字节进度判断。
		_, err = u.renewLease(ctx, session.ID)
		return []UploadSessionPart{}, err
	}

	store, err := u.registry.Get(session.StorageProvider)
	if err != nil {
		return nil, fmt.Errorf("storage provider %q: %w", session.StorageProvider, err)
	}
	parts, err := store.ListParts(ctx, session.StorageKey, session.MinioUploadID)
	if err != nil {
		return nil, fmt.Errorf("list object parts: %w", err)
	}
	out := make([]UploadSessionPart, len(parts))
	for i, p := range parts {
		out[i] = UploadSessionPart{
			PartNumber: p.PartNumber,
			ETag:       p.ETag,
			Size:       p.Size,
		}
	}
	if _, err := u.renewLease(ctx, session.ID); err != nil {
		return nil, err
	}
	return out, nil
}

// Renew 显式续约 lease，仅用作客户端心跳兜底；不签发 URL。
func (u *UploadSessionUseCase) Renew(ctx context.Context, act actor.Actor, uploadID string) (time.Time, error) {
	session, err := u.loadSession(ctx, act, uploadID)
	if err != nil {
		return time.Time{}, err
	}
	return u.renewLease(ctx, session.ID)
}

// Abort 取消上传：回收 MinIO multipart（如适用）+ 删 session 行。
func (u *UploadSessionUseCase) Abort(ctx context.Context, act actor.Actor, uploadID string) error {
	session, operationID, committed, err := u.claimAbort(ctx, act, uploadID)
	if err != nil {
		return err
	}
	if committed {
		// complete 响应丢失后客户端可能仍发出 best-effort abort；绝不能删除已提交 node 的对象。
		return nil
	}

	if err := u.cleanupPendingObjects(ctx, session); err != nil {
		// 保留清理认领，短租约到期后 janitor 继续回收。不能让这个会话重新签名或提交。
		return err
	}

	deleted, delErr := u.repo.DeleteClaimedPending(ctx, session.ID, operationID)
	if delErr != nil {
		return fmt.Errorf("delete upload session: %w", delErr)
	}
	if !deleted {
		return fmt.Errorf("%w: upload abort state changed", ErrConflict)
	}

	slog.InfoContext(ctx, "upload_session.abort",
		"upload_id", session.ID,
		"library_id", session.LibraryID,
	)
	return nil
}

// cleanupPendingObjects 由显式取消与过期回收共用。只有两个阶段均成功才能删除会话。
func (u *UploadSessionUseCase) cleanupPendingObjects(ctx context.Context, session domainsession.UploadSession) error {
	store, err := u.registry.Get(session.StorageProvider)
	if err != nil {
		return fmt.Errorf("storage provider %q: %w", session.StorageProvider, err)
	}
	if session.Mode == domainsession.ModeMultipart && session.MinioUploadID != "" {
		if err := store.AbortMultipartUpload(ctx, session.StorageKey, session.MinioUploadID); err != nil {
			return fmt.Errorf("cleanup multipart upload: %w", err)
		}
	}
	// multipart 已合并但节点事务失败时，分片会话消失，最终对象仍需回收。
	if err := store.Delete(ctx, session.StorageKey); err != nil {
		return fmt.Errorf("cleanup upload object: %w", err)
	}
	return nil
}

func (u *UploadSessionUseCase) claimAbort(
	ctx context.Context,
	act actor.Actor,
	uploadID string,
) (domainsession.UploadSession, string, bool, error) {
	id := strings.TrimSpace(uploadID)
	if id == "" {
		return domainsession.UploadSession{}, "", false, fmt.Errorf("%w: uploadId is required", ErrInvalidArgument)
	}
	// 每次回收独立认领，不能与客户端使用 uploadId 构造的完成操作碰撞。
	operationID := "internal:abort:" + uuid.NewString()
	var (
		claimed   domainsession.UploadSession
		committed bool
	)
	err := u.withinTx(ctx, func(txCtx context.Context) error {
		session, loadErr := u.repo.GetForUpdate(txCtx, id)
		if loadErr != nil {
			return mapUploadSessionLoadError(loadErr)
		}
		if session.ActorID != act.ID {
			return fmt.Errorf("%w: upload session not found", ErrNotFound)
		}
		if err := u.authorize(txCtx, act, session.LibraryID, authz.ActionUpload); err != nil {
			return err
		}
		if !session.ExpiresAt.IsZero() && time.Now().UTC().After(session.ExpiresAt) {
			return fmt.Errorf("%w: upload session lease expired", ErrExpired)
		}
		if session.Status == domainsession.StatusCommitted {
			claimed = session
			committed = true
			return nil
		}
		if session.Status != domainsession.StatusPending || session.ClientOperationID != "" {
			return fmt.Errorf("%w: upload completion or cleanup is already in progress", ErrConflict)
		}
		expiresAt := time.Now().UTC().Add(uploadCleanupClaimTTL)
		ok, claimErr := u.repo.ClaimOperation(txCtx, session.ID, operationID, expiresAt)
		if claimErr != nil {
			return fmt.Errorf("claim upload abort: %w", claimErr)
		}
		if !ok {
			return fmt.Errorf("%w: upload abort state changed", ErrConflict)
		}
		session.ClientOperationID = operationID
		session.ExpiresAt = expiresAt
		claimed = session
		return nil
	})
	return claimed, operationID, committed, err
}

// loadSession 拉取可继续上传的 pending 会话；已提交回执不能再 sign/list/renew。
func (u *UploadSessionUseCase) loadSession(ctx context.Context, act actor.Actor, uploadID string) (domainsession.UploadSession, error) {
	session, err := u.loadOwnedSession(ctx, act, uploadID)
	if err != nil {
		return domainsession.UploadSession{}, err
	}
	if session.Status != domainsession.StatusPending || session.ClientOperationID != "" {
		return domainsession.UploadSession{}, fmt.Errorf("%w: upload session is completing or completed", ErrConflict)
	}
	return session, nil
}

// loadOwnedSession 校验 actor、当前资料库上传权限和会话有效期。
func (u *UploadSessionUseCase) loadOwnedSession(ctx context.Context, act actor.Actor, uploadID string) (domainsession.UploadSession, error) {
	id := strings.TrimSpace(uploadID)
	if id == "" {
		return domainsession.UploadSession{}, fmt.Errorf("%w: uploadId is required", ErrInvalidArgument)
	}
	session, err := u.repo.Get(ctx, id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return domainsession.UploadSession{}, fmt.Errorf("%w: upload session not found", ErrNotFound)
		}
		return domainsession.UploadSession{}, err
	}
	if session.ActorID != act.ID {
		return domainsession.UploadSession{}, fmt.Errorf("%w: upload session not found", ErrNotFound)
	}
	if err := u.authorize(ctx, act, session.LibraryID, authz.ActionUpload); err != nil {
		return domainsession.UploadSession{}, err
	}
	if !session.ExpiresAt.IsZero() && time.Now().UTC().After(session.ExpiresAt) {
		return domainsession.UploadSession{}, fmt.Errorf("%w: upload session lease expired", ErrExpired)
	}
	return session, nil
}

func (u *UploadSessionUseCase) renewLease(ctx context.Context, uploadID string) (time.Time, error) {
	expiresAt := time.Now().UTC().Add(u.sessionTTL())
	ok, err := u.repo.UpdateExpiresAt(ctx, uploadID, expiresAt)
	if err != nil {
		return time.Time{}, fmt.Errorf("renew upload session: %w", err)
	}
	if !ok {
		return time.Time{}, fmt.Errorf("%w: upload session is completing or completed", ErrConflict)
	}
	return expiresAt, nil
}

func (u *UploadSessionUseCase) sessionTTL() time.Duration {
	if u.cfg != nil && u.cfg.Upload.SessionTTL > 0 {
		return u.cfg.Upload.SessionTTL
	}
	return 24 * time.Hour
}

func (u *UploadSessionUseCase) resolveProvider(override string, fileSize int64, ext, contentType string) (storage.ObjectStorage, string, error) {
	if alias := strings.TrimSpace(override); alias != "" {
		store, err := u.registry.Get(alias)
		if err != nil {
			return nil, "", fmt.Errorf("%w: storage provider %q: %v", ErrInvalidArgument, alias, err)
		}
		return store, alias, nil
	}
	store, alias, err := u.registry.Resolve(fileSize, ext, contentType)
	if err != nil {
		return nil, "", err
	}
	return store, alias, nil
}

func (u *UploadSessionUseCase) authorize(ctx context.Context, principal actor.Actor, libraryID uint64, action authz.Action) error {
	if u.authorizer == nil {
		return nil
	}
	return u.authorizer.Authorize(ctx, principal, authz.Resource{
		Kind: "library",
		ID:   fmt.Sprintf("%d", libraryID),
	}, action)
}

func (u *UploadSessionUseCase) writeAudit(ctx context.Context, principal actor.Actor, action string, success bool, metadata map[string]any) error {
	if u.auditLog == nil {
		return nil
	}
	return u.auditLog.Write(ctx, audit.Event{
		Actor:      principal,
		Action:     action,
		Resource:   "upload_session",
		Success:    success,
		OccurredAt: time.Now().UTC(),
		Metadata:   metadata,
	})
}

// runJanitor 5 分钟扫一次 expires_at <= now：pending 回收对象，committed 只删除过期回执。
func (u *UploadSessionUseCase) runJanitor() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-u.stopCh:
			return
		case <-ticker.C:
			u.sweepExpired()
		}
	}
}

func (u *UploadSessionUseCase) sweepExpired() {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	now := time.Now().UTC()
	sessions, err := u.repo.ListExpiredBefore(ctx, now, 100)
	if err != nil {
		slog.WarnContext(ctx, "upload_session.sweep.list_failed", "error", err)
		return
	}
	for _, s := range sessions {
		switch s.Status {
		case domainsession.StatusCommitted:
			if _, delErr := u.repo.DeleteExpiredCommitted(ctx, s.ID, now); delErr != nil {
				slog.WarnContext(ctx, "upload_session.sweep.delete_receipt_failed",
					"upload_id", s.ID, "error", delErr)
			}
			continue
		case domainsession.StatusPending:
			operationID := "internal:janitor:" + uuid.NewString()
			claimed, claimErr := u.repo.ClaimExpiredForCleanup(
				ctx,
				s.ID,
				now,
				operationID,
				time.Now().UTC().Add(uploadCleanupClaimTTL),
			)
			if claimErr != nil {
				slog.WarnContext(ctx, "upload_session.sweep.claim_failed",
					"upload_id", s.ID, "error", claimErr)
				continue
			}
			if !claimed {
				continue
			}
			if cleanupErr := u.cleanupPendingObjects(ctx, s); cleanupErr != nil {
				slog.WarnContext(ctx, "upload_session.sweep.cleanup_failed",
					"upload_id", s.ID, "error", cleanupErr)
				continue
			}
			if _, delErr := u.repo.DeleteClaimedPending(ctx, s.ID, operationID); delErr != nil {
				slog.WarnContext(ctx, "upload_session.sweep.delete_failed",
					"upload_id", s.ID, "error", delErr)
			}
		default:
			slog.WarnContext(ctx, "upload_session.sweep.unknown_status",
				"upload_id", s.ID, "status", s.Status)
		}
	}
}

func resolveDirectUploadContentType(declared, extWithDot string) string {
	contentType := strings.TrimSpace(declared)
	if contentType == "" || strings.EqualFold(contentType, defaultUploadContentType) {
		byExt := strings.TrimSpace(mime.TypeByExtension(extWithDot))
		if byExt != "" {
			contentType = byExt
		}
	}
	if contentType == "" {
		contentType = defaultUploadContentType
	}
	return contentType
}
