package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	domainnode "omniflow-go/internal/domain/node"
	domainsession "omniflow-go/internal/domain/uploadsession"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/storage"
)

const (
	emptyFileSessionPrefix = "empty:"
	emptyFileContentType   = "text/plain; charset=utf-8"
	emptyFileCreateWindow  = 24 * time.Hour
)

var emptyFileOperationPattern = regexp.MustCompile(`^ef1-([0-9]{13})-[0-9a-f]{32}$`)

// CreateEmptyFileCommand 将一次新建或核对绑定到同一账号和完整请求。
type CreateEmptyFileCommand struct {
	Actor             actor.Actor
	ClientOperationID string
	LibraryID         uint64
	ParentID          uint64
	Name              string
	Ext               string
	StorageProvider   string
	DryRun            bool
}

// EmptyFileResult 仅在提交已确认时附带创建当时的节点快照。
type EmptyFileResult struct {
	ClientOperationID string           `json:"clientOperationId"`
	LibraryID         uint64           `json:"libraryId"`
	ParentID          uint64           `json:"parentId"`
	Name              string           `json:"name"`
	Ext               string           `json:"ext"`
	StorageProvider   string           `json:"storageProvider"`
	State             string           `json:"state"`
	Replayed          bool             `json:"replayed"`
	Node              *domainnode.Node `json:"node,omitempty"`
}

// CreateEmptyFile 在同一事务内提交完整文件绑定和可重放回执。
func (u *UploadSessionUseCase) CreateEmptyFile(ctx context.Context, cmd CreateEmptyFileCommand) (EmptyFileResult, error) {
	return u.emptyFile(ctx, cmd, false)
}

// ReconcileEmptyFile 与创建使用相同的锁。未命中仅代表此刻还没有提交。
func (u *UploadSessionUseCase) ReconcileEmptyFile(ctx context.Context, cmd CreateEmptyFileCommand) (EmptyFileResult, error) {
	return u.emptyFile(ctx, cmd, true)
}

func (cmd CreateEmptyFileCommand) validate() (time.Time, error) {
	match := emptyFileOperationPattern.FindStringSubmatch(cmd.ClientOperationID)
	if match == nil || cmd.LibraryID == 0 || cmd.LibraryID > math.MaxInt64 || cmd.ParentID == 0 || cmd.ParentID > math.MaxInt64 ||
		strings.TrimSpace(cmd.Name) == "" || utf8.RuneCountInString(cmd.Name) > maxNodeNameLength ||
		cmd.Ext != normalizeNodeExt(cmd.Ext) || strings.ContainsAny(cmd.Ext, "/\\") || utf8.RuneCountInString(cmd.Ext) > maxNodeExtLength ||
		cmd.StorageProvider == "" || cmd.StorageProvider != strings.TrimSpace(cmd.StorageProvider) {
		return time.Time{}, fmt.Errorf("%w: invalid empty file request", ErrInvalidArgument)
	}
	ms, _ := strconv.ParseInt(match[1], 10, 64) // 正则已限制为 13 位十进制数。
	issued := time.UnixMilli(ms)
	if issued.After(time.Now().Add(5 * time.Minute)) {
		return time.Time{}, fmt.Errorf("%w: clientOperationId is in the future", ErrInvalidArgument)
	}
	return issued, nil
}

func (u *UploadSessionUseCase) emptyFile(ctx context.Context, cmd CreateEmptyFileCommand, lookup bool) (EmptyFileResult, error) {
	actorID, err := mutationActorID(cmd.Actor)
	if err != nil {
		return EmptyFileResult{}, err
	}
	issued, err := cmd.validate()
	if err != nil {
		return EmptyFileResult{}, err
	}
	if u.authorizer == nil {
		return EmptyFileResult{}, ErrForbidden
	}
	if u.tx == nil || u.repo == nil || u.nodes == nil {
		return EmptyFileResult{}, fmt.Errorf("%w: empty file persistence is not configured", ErrInvalidArgument)
	}
	operationID := "internal:empty:" + cmd.ClientOperationID
	result := EmptyFileResult{
		ClientOperationID: cmd.ClientOperationID, LibraryID: cmd.LibraryID, ParentID: cmd.ParentID,
		Name: cmd.Name, Ext: cmd.Ext, StorageProvider: cmd.StorageProvider,
	}
	var attempted storage.ObjectStorage
	var create CreateNodeCommand
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err = runMutationTx(ctx, u.tx, cmd.DryRun && !lookup, func(txCtx context.Context) error {
		if err := u.repo.LockEmptyFileOperation(txCtx, actorID, operationID); err != nil {
			return err
		}
		if err := u.authorize(txCtx, cmd.Actor, cmd.LibraryID, authz.ActionRead); err != nil {
			return err
		}
		if err := u.authorize(txCtx, cmd.Actor, cmd.LibraryID, authz.ActionWrite); err != nil {
			return err
		}
		session, err := u.repo.GetByOperationIDAndActor(txCtx, actorID, operationID)
		now := time.Now().UTC()
		if err == nil && now.Before(session.ExpiresAt) {
			return result.replay(session, actorID, operationID)
		}
		if err != nil && !errors.Is(err, repository.ErrNotFound) {
			return err
		}
		// 回执已过期，或操作本身已超出首次执行窗口，不能据查无记录重新创建。
		if err == nil || !now.Before(issued.Add(emptyFileCreateWindow)) {
			if lookup {
				result.State = UploadCompletionStateUnknown
				return nil
			}
			return ErrExpired
		}
		if lookup {
			result.State = UploadCompletionStateUncommitted
			return nil
		}
		store, session, err := u.prepareEmptyFile(txCtx, cmd, actorID, operationID)
		if err != nil {
			return err
		}
		create = CreateNodeCommand{
			Actor: cmd.Actor, LibraryID: cmd.LibraryID, ParentID: cmd.ParentID, StrictParent: true,
			Name: cmd.Name, Ext: cmd.Ext, Type: domainnode.TypeFile, MIMEType: emptyFileContentType,
			StorageProvider: session.StorageProvider, StorageBucket: store.Bucket(), StorageKey: session.StorageKey,
			ConflictPolicy: NodeNameConflictError, DryRun: cmd.DryRun,
		}
		if !cmd.DryRun {
			// 对象先于同级命名锁写入。只有本次随机键可在明确回滚后清理。
			attempted = store
			if err := uploadEmptyFile(txCtx, store, session); err != nil {
				return err
			}
		}
		node, err := u.nodes.createInExistingTransaction(txCtx, create)
		if err != nil {
			return err
		}
		if !node.FileSizeKnown || !result.matches(node, session.StorageKey) || node.StorageBucket != create.StorageBucket {
			return fmt.Errorf("%w: incomplete empty file binding", ErrConflict)
		}
		if cmd.DryRun {
			return nil
		}
		receipt, err := json.Marshal(node)
		if err != nil {
			return err
		}
		completed := time.Now().UTC()
		ok, err := u.repo.MarkCommitted(txCtx, session.ID, operationID, node.ID, 0, string(receipt), completed, completed.Add(uploadCompletionReceiptTTL))
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: empty file receipt changed", ErrConflict)
		}
		result.State, result.Node = UploadCompletionStateCommitted, &node
		return nil
	})
	if err != nil {
		if attempted != nil && result.Node != nil {
			// 回调已完成，COMMIT 结果未知，可能已经有节点引用此对象。
			return EmptyFileResult{}, fmt.Errorf("empty file commit outcome unknown: %w", err)
		}
		if attempted != nil {
			cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer stop()
			if cleanupErr := attempted.Delete(cleanupCtx, create.StorageKey); cleanupErr != nil {
				slog.WarnContext(cleanupCtx, "empty_file.cleanup_failed", "operation_id", cmd.ClientOperationID)
			}
		}
		return EmptyFileResult{}, err
	}
	if !lookup && cmd.DryRun {
		result.State, result.Node, result.Replayed = "validated", nil, false
	}
	if !lookup && !result.Replayed {
		if !cmd.DryRun {
			u.nodes.recordCreateSuccess(ctx, create, *result.Node)
		}
		_ = u.writeAudit(ctx, cmd.Actor, "empty_file.create", true, map[string]any{
			"library_id": cmd.LibraryID, "parent_id": cmd.ParentID, "operation_id": cmd.ClientOperationID,
			"dry_run": cmd.DryRun, "mode": resolveMutationMode(cmd.DryRun),
		})
	}
	return result, nil
}

func emptyFileSuffix(ext string) string {
	if ext == "" {
		return ""
	}
	return "." + ext
}

// 只接受专用会话的完整原始回执，节点后来被改写或移走都不再操作该节点。
func (r *EmptyFileResult) replay(s domainsession.UploadSession, actorID, operationID string) error {
	if !strings.HasPrefix(s.ID, emptyFileSessionPrefix) || s.ID == emptyFileSessionPrefix || s.ActorID != actorID || s.ClientOperationID != operationID ||
		s.LibraryID != r.LibraryID || s.ParentID != r.ParentID || !s.StrictParent || s.StorageProvider != r.StorageProvider ||
		s.FileName != r.Name+emptyFileSuffix(r.Ext) || s.Mode != domainsession.ModeSingle || s.FileSize != 0 ||
		s.PartSize != 1 || s.MinioUploadID != "" || s.ContentType != emptyFileContentType ||
		s.CompletedAt.IsZero() || !s.CompletedAt.Before(s.ExpiresAt) {
		return fmt.Errorf("%w: empty file operation mismatch", ErrConflict)
	}
	node, err := decodeUploadCompletionNode(s)
	if err != nil {
		return err
	}
	if !r.matches(node, s.StorageKey) {
		return fmt.Errorf("%w: empty file receipt mismatch", ErrConflict)
	}
	node.FileSizeKnown = true
	r.State, r.Node, r.Replayed = UploadCompletionStateCommitted, &node, true
	return nil
}

func (r EmptyFileResult) matches(n domainnode.Node, key string) bool {
	return n.ID > 0 && n.ID <= math.MaxInt64 && n.ID != r.ParentID && n.Type == domainnode.TypeFile &&
		n.LibraryID == r.LibraryID && n.ParentID == r.ParentID &&
		n.Name == r.Name && n.Ext == r.Ext && n.FileSize == 0 && n.MIMEType == emptyFileContentType &&
		n.StorageProvider == r.StorageProvider && !n.StorageBucketInferred && strings.TrimSpace(n.StorageBucket) != "" &&
		strings.TrimSpace(key) != "" && n.StorageKey == key
}

// 内部会话从不单独提交，严格父目录的共享锁持续到本次事务结束。
func (u *UploadSessionUseCase) prepareEmptyFile(ctx context.Context, cmd CreateEmptyFileCommand, actorID, operationID string) (storage.ObjectStorage, domainsession.UploadSession, error) {
	var session domainsession.UploadSession
	if u.registry == nil {
		return nil, session, fmt.Errorf("%w: object storage not configured", ErrInvalidArgument)
	}
	if err := u.nodes.ensureNodesConfigured(); err != nil {
		return nil, session, err
	}
	store, err := u.registry.GetExact(cmd.StorageProvider)
	if err != nil || store == nil || strings.TrimSpace(store.Bucket()) == "" {
		return nil, session, fmt.Errorf("%w: unavailable storage provider", ErrInvalidArgument)
	}
	suffix := emptyFileSuffix(cmd.Ext)
	session, err = u.repo.Create(ctx, domainsession.CreateInput{
		ID: emptyFileSessionPrefix + uuid.NewString(), ActorID: actorID,
		LibraryID: cmd.LibraryID, ParentID: cmd.ParentID, StrictParent: true,
		FileName: cmd.Name + suffix, StorageKey: fmt.Sprintf("libraries/%d/%s%s", cmd.LibraryID, uuid.NewString(), suffix),
		StorageProvider: cmd.StorageProvider, ContentType: emptyFileContentType, Mode: domainsession.ModeSingle, PartSize: 1,
		ExpiresAt: time.Now().UTC().Add(uploadCompletionClaimMinTTL),
	})
	if err != nil {
		return nil, session, mapUploadSessionLoadError(err)
	}
	ok, err := u.repo.ClaimOperation(ctx, session.ID, operationID, session.ExpiresAt)
	if err != nil {
		return nil, session, err
	}
	if !ok {
		return nil, session, fmt.Errorf("%w: cannot claim empty file operation", ErrConflict)
	}
	return store, session, nil
}

func uploadEmptyFile(ctx context.Context, store storage.ObjectStorage, session domainsession.UploadSession) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := store.Upload(ctx, session.StorageKey, strings.NewReader(""), 0, emptyFileContentType); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := verifyUploadObjectSize(ctx, store, session, nil); err != nil {
		return err
	}
	return ctx.Err()
}
