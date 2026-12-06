package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/storage"
)

// MountedStorageCleanupTimeout 为清理和逐对象复核设置总期限。
const MountedStorageCleanupTimeout = 10 * time.Minute

// MountedStorageCleanupCommand 显式指定删除实体的存储、保留实体的存储和核对目录。
type MountedStorageCleanupCommand struct {
	Actor                                actor.Actor
	LibraryID, FolderID                  uint64
	DeleteBytesFrom, KeepBytesFrom, Plan string
	DryRun                               bool
}

// MountedStorageCleanupResult 记录核对范围，续作时只计算仍需处理的实体。
type MountedStorageCleanupResult struct {
	DryRun          bool   `json:"dryRun"`
	Plan            string `json:"plan"`
	Files           int64  `json:"files"`
	CatalogRecords  int64  `json:"catalogRecords"`
	LocalObjects    int64  `json:"localObjects"`
	LocalBytes      int64  `json:"localBytes"`
	RetainedObjects int64  `json:"retainedObjects"`
	RetainedBytes   int64  `json:"retainedBytes"`
	SharedObjects   int64  `json:"sharedObjects"`
	Pending         int64  `json:"pending"`
	Resuming        bool   `json:"resuming"`
}

func cleanupDigest(value any) string {
	// 输入只由固定结构的字符串、整数和布尔值组成。
	b, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func mountedCleanupStores(reg *storage.StorageRegistry, cmd MountedStorageCleanupCommand) (storage.OrphanPurger, storage.MountedCleanupTicket, error) {
	ticket := storage.MountedCleanupTicket{FolderID: cmd.FolderID, DeleteBytesFrom: cmd.DeleteBytesFrom, KeepBytesFrom: cmd.KeepBytesFrom}
	del, name, ok := reg.ProviderConfigByAlias(cmd.DeleteBytesFrom)
	keep, kname, kok := reg.ProviderConfigByAlias(cmd.KeepBytesFrom)
	if !ok || !kok || name != cmd.DeleteBytesFrom || kname != cmd.KeepBytesFrom || name == kname ||
		del.Bucket == "" || keep.Bucket == "" || (strings.EqualFold(del.Endpoint, keep.Endpoint) && del.Bucket == keep.Bucket) {
		return nil, ticket, fmt.Errorf("%w: expected two distinct configured storage destinations", ErrInvalidArgument)
	}
	ticket.StorageBinding = cleanupDigest([]any{name, del.Type, del.Endpoint, del.UseSSL, del.Bucket,
		kname, keep.Type, keep.Endpoint, keep.UseSSL, keep.Bucket})
	store, err := reg.Get(name)
	if err != nil {
		return nil, ticket, ErrRecoveryUnavailable
	}
	purger, ok := store.(storage.OrphanPurger)
	if !ok {
		return nil, ticket, ErrRecoveryUnavailable
	}
	return purger, ticket, nil
}

func mountedCleanupPlan(objects []storage.MountedCleanupObject, cmd MountedStorageCleanupCommand, ticket storage.MountedCleanupTicket) (MountedStorageCleanupResult, []storage.RecoveryObject, error) {
	sort.Slice(objects, func(i, j int) bool { return objects[i].NodeID < objects[j].NodeID })
	res := MountedStorageCleanupResult{DryRun: cmd.DryRun, Files: int64(len(objects))}
	var pending []storage.RecoveryObject
	for _, o := range objects {
		if !o.Shared {
			res.CatalogRecords++
		}
		switch o.Provider {
		case cmd.KeepBytesFrom:
			res.RetainedObjects++
			res.RetainedBytes += o.ContentLength
		case cmd.DeleteBytesFrom:
			if o.Shared || o.KeepBytes {
				res.SharedObjects++
				continue
			}
			pending = append(pending, o.RecoveryObject)
			res.LocalObjects++
			res.LocalBytes += o.ContentLength
		default:
			return res, nil, fmt.Errorf("%w: folder contains another storage provider", ErrConflict)
		}
	}
	res.Plan = cleanupDigest([]any{cmd.LibraryID, ticket, objects})
	return res, pending, nil
}

// CleanupMountedStorage 先提交引用变更及待清理凭据，再逐一清理本地实体。
func (u *DirectoryUseCase) CleanupMountedStorage(ctx context.Context, cmd MountedStorageCleanupCommand) (_ *MountedStorageCleanupResult, opErr error) {
	if cmd.LibraryID == 0 || cmd.FolderID == 0 || cmd.DeleteBytesFrom == "" || cmd.KeepBytesFrom == "" || cmd.DeleteBytesFrom == cmd.KeepBytesFrom ||
		cmd.DryRun && cmd.Plan != "" || !cmd.DryRun && len(cmd.Plan) != 64 {
		return nil, fmt.Errorf("%w: invalid cleanup scope or plan", ErrInvalidArgument)
	}
	version, err := u.authorizeOrphanOwner(ctx, cmd.Actor, cmd.LibraryID, true)
	if err != nil {
		return nil, err
	}
	if u.nodes == nil || u.nodes.nodes == nil || u.nodes.tx == nil || u.registry == nil {
		return nil, ErrRecoveryUnavailable
	}
	purger, ticket, err := mountedCleanupStores(u.registry, cmd)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, MountedStorageCleanupTimeout)
	defer cancel()
	authorize := func(c context.Context) error {
		v, err := u.authorizeOrphanOwner(c, cmd.Actor, cmd.LibraryID, true)
		if err == nil && v != version {
			return authz.ErrLibraryLocked
		}
		return err
	}
	repo := u.nodes.nodes
	var res MountedStorageCleanupResult
	defer func() {
		_ = u.writeAudit(ctx, cmd.Actor, "storage.mounted.cleanup", opErr == nil, map[string]any{
			"library_id": cmd.LibraryID, "folder_id": cmd.FolderID, "dry_run": cmd.DryRun,
			"files": res.Files, "local_objects": res.LocalObjects, "retained_objects": res.RetainedObjects,
			"pending": res.Pending, "resuming": res.Resuming,
		})
	}()
	objects, saved, err := repo.PendingMountedCleanup(ctx, cmd.LibraryID, cmd.FolderID)
	if err != nil {
		return nil, err
	}
	var pending []storage.RecoveryObject
	if len(objects) > 0 {
		ticket.Plan = saved.Plan
		if saved != ticket || (!cmd.DryRun && cmd.Plan != saved.Plan) {
			return nil, ErrConflict
		}
		pending = objects
		res = MountedStorageCleanupResult{DryRun: cmd.DryRun, Plan: ticket.Plan, Resuming: true, LocalObjects: int64(len(pending)), Pending: int64(len(pending))}
		for _, o := range pending {
			res.LocalBytes += o.ContentLength
		}
	} else {
		res, pending, err = u.beginMountedCleanup(ctx, cmd, ticket, purger, authorize)
		if err != nil {
			return nil, mountedCleanupError(err)
		}
		if cmd.DryRun {
			return &res, nil
		}
		ticket.Plan = res.Plan
		res.Pending = int64(len(pending))
	}
	for _, obj := range pending {
		err := u.nodes.withinTx(ctx, func(tx context.Context) error {
			if err := repo.LockLibrariesForMove(tx, cmd.LibraryID, cmd.LibraryID); err != nil {
				return err
			}
			if err := authorize(tx); err != nil {
				return err
			}
			ref, err := repo.LockPendingMountedObject(tx, cmd.LibraryID, ticket, obj.ID)
			if err != nil || ref == nil {
				return err
			}
			if *ref != obj || ref.Provider != cmd.DeleteBytesFrom {
				return ErrConflict
			}
			if ref.PurgeStamp == "" {
				return ErrConflict
			}
			if cmd.DryRun {
				stamp, err := purger.InspectOrphanObject(tx, *ref)
				if err != nil {
					return mountedPhysicalError(ctx, obj.ID, "preview", err)
				}
				if !storage.IsPurgeStampSubset(stamp, ref.PurgeStamp) {
					return ErrConflict
				}
				return nil
			}
			if _, err := purger.PurgeInspectedOrphanObject(tx, *ref, ref.PurgeStamp); err != nil {
				return mountedPhysicalError(ctx, obj.ID, "pending", err)
			}
			return repo.FinishPendingMountedObject(tx, cmd.LibraryID, ticket, obj.ID)
		})
		if err != nil {
			return nil, mountedCleanupError(err)
		}
		if !cmd.DryRun {
			res.Pending--
		}
	}
	if !cmd.DryRun {
		left, _, err := repo.PendingMountedCleanup(ctx, cmd.LibraryID, cmd.FolderID)
		if err != nil {
			return nil, err
		}
		if len(left) != 0 {
			return nil, ErrConflict
		}
	}
	if err := authorize(ctx); err != nil {
		return nil, err
	}
	return &res, nil
}

// beginMountedCleanup 在对象存储预检期间释放数据库锁；提交时必须再次匹配相同的清单和引用。
func (u *DirectoryUseCase) beginMountedCleanup(ctx context.Context, cmd MountedStorageCleanupCommand, ticket storage.MountedCleanupTicket, purger storage.OrphanPurger, authorize func(context.Context) error) (MountedStorageCleanupResult, []storage.RecoveryObject, error) {
	var result MountedStorageCleanupResult
	var refs []storage.RecoveryObject
	repo := u.nodes.nodes
	prepare := func(tx context.Context) ([]storage.MountedCleanupObject, error) {
		if err := repo.LockLibrariesForMove(tx, cmd.LibraryID, cmd.LibraryID); err != nil {
			return nil, err
		}
		if err := authorize(tx); err != nil {
			return nil, err
		}
		return repo.PrepareMountedCleanup(tx, cmd.LibraryID, cmd.FolderID)
	}
	err := u.nodes.withinTx(ctx, func(tx context.Context) error {
		rows, err := prepare(tx)
		if err != nil {
			return err
		}
		result, refs, err = mountedCleanupPlan(rows, cmd, ticket)
		return err
	})
	if err != nil {
		return result, nil, err
	}
	logicalPlan := result.Plan
	stamps := make(map[int64]string, len(refs))
	for i, ref := range refs {
		if err := authorize(ctx); err != nil {
			return result, nil, err
		}
		stamp, err := purger.InspectOrphanObject(ctx, ref)
		if err != nil || stamp == "" {
			return result, nil, mountedPhysicalError(ctx, ref.ID, "preview", err)
		}
		refs[i].PurgeStamp = stamp
		stamps[ref.ID] = stamp
	}
	result.Plan = cleanupDigest([]any{logicalPlan, stamps})
	if !cmd.DryRun && result.Plan != cmd.Plan {
		return result, nil, ErrConflict
	}
	err = u.nodes.withinMutationTx(ctx, cmd.DryRun, func(tx context.Context) error {
		rows, err := prepare(tx)
		if err != nil {
			return err
		}
		current, _, err := mountedCleanupPlan(rows, cmd, ticket)
		if err != nil {
			return err
		}
		if current.Plan != logicalPlan {
			return ErrConflict
		}
		for i := range rows {
			rows[i].PurgeStamp = stamps[rows[i].ID]
		}
		ticket.Plan = result.Plan
		if err := repo.DeleteMountedCleanupRecords(tx, cmd.LibraryID, cmd.FolderID, rows, ticket); err != nil {
			return err
		}
		return authorize(tx)
	})
	return result, refs, err
}

func mountedCleanupError(err error) error {
	switch {
	case errors.Is(err, repository.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, repository.ErrConflict), errors.Is(err, repository.ErrInvalidState):
		return ErrConflict
	default:
		return err
	}
}

func mountedPhysicalError(ctx context.Context, id int64, stage string, cause error) error {
	slog.WarnContext(ctx, "storage.mounted.cleanup.object_failed", "object_id", id, "stage", stage, "cause_type", fmt.Sprintf("%T", cause))
	return fmt.Errorf("%w: object %d (%s)", ErrRecoveryUnavailable, id, stage)
}
