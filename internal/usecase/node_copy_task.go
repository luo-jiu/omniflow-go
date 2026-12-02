package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	domainnode "omniflow-go/internal/domain/node"
	"omniflow-go/internal/repository"
)

const copyTaskExpiry = NodeCopyTimeout + 30*time.Second

func copyTaskFingerprint(cmd CopyNodeCommand) string {
	// 同一身份的不同窗口或重新登录可能有不同 scopes；身份属于主键，参数摘要只绑定用户请求。
	cmd.Actor = actor.Actor{}
	if cmd.ConflictPolicy == "" {
		cmd.ConflictPolicy = NodeNameConflictError
	}
	payload, _ := json.Marshal(cmd)
	hash := sha256.Sum256(payload)
	return hex.EncodeToString(hash[:])
}

func validCopyOperation(id string) bool {
	value, err := uuid.Parse(id)
	return err == nil && value != uuid.Nil && value.String() == id
}

// StartCopyTask 创建操作或返回已有操作，成功登记后脱离 HTTP 请求生命周期执行。
func (u *NodeUseCase) StartCopyTask(ctx context.Context, cmd CopyNodeCommand, operation string) (domainnode.CopyTask, error) {
	var empty domainnode.CopyTask
	if err := u.ensureNodesConfigured(); err != nil {
		return empty, err
	}
	if !validCopyOperation(operation) || cmd.DryRun || cmd.NodeID == 0 || cmd.ParentID == 0 || cmd.LibraryID == 0 {
		return empty, ErrInvalidArgument
	}
	if cmd.TargetLibraryID == 0 {
		cmd.TargetLibraryID = cmd.LibraryID
	}
	owner, err := mutationActorID(cmd.Actor)
	if err != nil {
		return empty, err
	}
	if err := u.authorizeNodeCopy(ctx, cmd); err != nil {
		return empty, err
	}
	task := domainnode.CopyTask{ActorID: owner, OperationID: operation, RequestHash: copyTaskFingerprint(cmd),
		SourceNodeID: cmd.NodeID, SourceLibraryID: cmd.LibraryID, TargetLibraryID: cmd.TargetLibraryID,
		ParentID: cmd.ParentID, State: "running", CreatedAt: time.Now().UTC()}
	replay := func() (domainnode.CopyTask, error) {
		row, err := u.nodes.ReadCopyTask(ctx, owner, operation)
		if err != nil {
			return empty, err
		}
		if row.RequestHash != task.RequestHash {
			return empty, ErrConflict
		}
		if row.State == "running" && time.Since(row.CreatedAt) > copyTaskExpiry {
			if err := u.nodes.RetireExpiredCopyTask(ctx, owner, operation, time.Now().Add(-copyTaskExpiry)); err != nil {
				return empty, err
			}
			return u.nodes.ReadCopyTask(ctx, owner, operation)
		}
		return row, nil
	}
	select {
	case u.copySlots <- struct{}{}:
	default:
		row, err := replay()
		if errors.Is(err, repository.ErrNotFound) {
			return empty, newClientMessageError(ErrConflict, "已有多个复制任务正在执行，请稍后再试")
		}
		return row, err
	}
	created, err := u.nodes.ClaimCopyTask(ctx, task)
	if !created || err != nil {
		<-u.copySlots
		if err != nil {
			return empty, err
		}
		return replay()
	}
	go func() {
		defer func() { <-u.copySlots }()
		worker, cancel := context.WithDeadline(context.WithoutCancel(ctx), task.CreatedAt.Add(NodeCopyTimeout))
		defer cancel()
		tracker := copyTaskTracker{task: task, u: u, ctx: worker}
		_, err := u.copyNode(worker, cmd, &tracker)
		if err == nil {
			return
		}
		// 同事务完成标记优先。如果提交 ACK 丢失，条件更新最多把仍未提交的任务标为失败。
		finish, stop := context.WithTimeout(context.WithoutCancel(worker), 5*time.Second)
		defer stop()
		tracker.task.State = "failed"
		tracker.task.ErrorMessage = copyFailureMessage(err)
		updateErr := u.nodes.UpdateCopyTask(finish, tracker.task)
		if updateErr == nil && len(tracker.uncertainObjects) > 0 {
			// 只有失败标记成功才证明原提交未生效。已经完成或仍未知时继续保留其对象。
			cleanupNodeCopies(finish, tracker.uncertainObjects)
		}
		if updateErr != nil && !errors.Is(updateErr, repository.ErrNotFound) {
			slog.ErrorContext(finish, "node.copy.task_status_failed", "operation_id", operation, "error", updateErr)
		}
		slog.WarnContext(finish, "node.copy.task_failed", "operation_id", operation, "error", err)
	}()
	return task, nil
}

func copyFailureMessage(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "复制超时"
	case errors.Is(err, ErrNotFound):
		return "源节点或目标目录已不存在"
	case errors.Is(err, authz.ErrLibraryLocked), errors.Is(err, authz.ErrPermissionDenied):
		return "资料库已锁定或权限已变更"
	case errors.Is(err, ErrConflict):
		return "文件内容或目标目录存在冲突"
	case errors.Is(err, ErrInvalidArgument):
		return err.Error()
	default:
		return "复制失败，请检查存储连接和目标目录"
	}
}

func presentCopyTask(task domainnode.CopyTask) domainnode.CopyTask {
	// 后端异常退出会释放数据库事务。过期操作保持保留，重放不再创建副本。
	if task.State == "running" && time.Since(task.CreatedAt) > copyTaskExpiry {
		task.State = "interrupted"
		task.ErrorMessage = "任务已中断，尚无提交回执"
	}
	return task
}

// CopyTask 读取本人操作的回执，每次重新校验两库权限和锁。
func (u *NodeUseCase) CopyTask(ctx context.Context, principal actor.Actor, operation string) (domainnode.CopyTask, error) {
	var empty domainnode.CopyTask
	if !validCopyOperation(operation) {
		return empty, ErrInvalidArgument
	}
	owner, err := mutationActorID(principal)
	if err != nil {
		return empty, err
	}
	row, err := u.nodes.ReadCopyTask(ctx, owner, operation)
	if errors.Is(err, repository.ErrNotFound) {
		return empty, ErrNotFound
	}
	if err != nil {
		return empty, err
	}
	if err := u.authorizeNodeCopy(ctx, CopyNodeCommand{Actor: principal, LibraryID: row.SourceLibraryID, TargetLibraryID: row.TargetLibraryID}); err != nil {
		return empty, err
	}
	return presentCopyTask(row), nil
}

// CopyTasks 返回最近一百项中的可见记录，每个权限组合在本次读取只检查一次。
func (u *NodeUseCase) CopyTasks(ctx context.Context, principal actor.Actor, visibleOnly bool) ([]domainnode.CopyTask, error) {
	owner, err := mutationActorID(principal)
	if err != nil {
		return nil, err
	}
	rows, err := u.nodes.RecentCopyTasks(ctx, owner, visibleOnly)
	if err != nil {
		return nil, err
	}
	allowed := map[[2]uint64]bool{}
	out := make([]domainnode.CopyTask, 0, len(rows))
	for _, row := range rows {
		key := [2]uint64{row.SourceLibraryID, row.TargetLibraryID}
		if _, ok := allowed[key]; !ok {
			err := u.authorizeNodeCopy(ctx, CopyNodeCommand{Actor: principal, LibraryID: key[0], TargetLibraryID: key[1]})
			if err != nil && !errors.Is(err, authz.ErrLibraryLocked) && !errors.Is(err, authz.ErrPermissionDenied) {
				return nil, err
			}
			allowed[key] = err == nil
		}
		if allowed[key] {
			out = append(out, presentCopyTask(row))
		}
	}
	return out, nil
}

type copyTaskTracker struct {
	uncertainObjects []nodeCopyItem
	task             domainnode.CopyTask
	u                *NodeUseCase
	ctx              context.Context
	lastFlush        time.Time
}

func (t *copyTaskTracker) planned(items []nodeCopyItem) {
	n := items[0].node
	t.task.DisplayName = n.Name
	if n.Type == domainnode.TypeFile && n.Ext != "" {
		t.task.DisplayName += "." + n.Ext
	}
	for _, item := range items {
		if item.store != nil {
			t.task.TotalFiles++
			t.task.TotalBytes += item.node.FileSize
		}
	}
	t.flush()
}

func (t *copyTaskTracker) Write(b []byte) (int, error) {
	t.task.TransferredBytes += int64(len(b))
	t.flush()
	return len(b), nil
}

func (t *copyTaskTracker) flush() {
	if time.Since(t.lastFlush) < 300*time.Millisecond {
		return
	}
	t.lastFlush = time.Now()
	progressCtx, cancel := context.WithTimeout(t.ctx, 250*time.Millisecond)
	defer cancel()
	// 进度限时并使用外层连接；暂时无法发布进度不影响复制事务。
	_ = t.u.nodes.UpdateCopyTask(progressCtx, t.task)
}

func (t *copyTaskTracker) complete(txCtx context.Context, result CopyNodeResult) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	row := t.task
	row.State, row.Result = "completed", data
	return t.u.nodes.UpdateCopyTask(txCtx, row)
}
