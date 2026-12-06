package usecase

import (
	"context"
	"errors"
	"testing"

	domain "omniflow-go/internal/domain/migration"
	"omniflow-go/internal/repository"
)

// 首次事务在执行完回调后回滚，或提交成功但丢失回执；后续收尾使用正常事务。
type migrationCommitFault struct {
	repository.Transactor
	rollback bool
	injected bool
}

func (tx *migrationCommitFault) WithinTx(ctx context.Context, fn func(context.Context) error) error {
	if tx.injected {
		return tx.Transactor.WithinTx(ctx, fn)
	}
	tx.injected = true
	fault := errors.New("connection lost during commit")
	err := tx.Transactor.WithinTx(ctx, func(txCtx context.Context) error {
		if err := fn(txCtx); err != nil {
			return err
		}
		if tx.rollback {
			return fault
		}
		return nil
	})
	if err != nil {
		return err
	}
	return fault
}

func TestMigrationCleanupUsesCommittedItemAfterLostAcknowledgement(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		rollback bool
	}{
		{name: "committed"},
		{name: "rolled back", rollback: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newMixedMigrationFixture(t, 2)
			item := f.claim(t)
			original := f.src.objects[item.SourceKey]
			f.uc.tx = &migrationCommitFault{Transactor: f.uc.tx, rollback: scenario.rollback}
			err := f.uc.processItem(f.ctx, item)
			if (err != nil) != scenario.rollback {
				t.Fatalf("unexpected processing result: %v", err)
			}
			task, err := f.repo.GetTask(f.ctx, f.taskID)
			if err != nil {
				t.Fatal(err)
			}
			_, hasSource := f.src.objects[item.SourceKey]
			_, hasTarget := f.dst.objects[item.TargetKey]
			if hasSource != scenario.rollback || hasTarget == scenario.rollback {
				t.Fatalf("unexpected physical copies: source=%v target=%v", hasSource, hasTarget)
			}
			if got := f.readFile(t, uint64(item.StorageObjectID+100)); got != original {
				t.Fatalf("downloaded %q, want %q", got, original)
			}
			wantCompleted, wantFailed := int32(1), int32(0)
			if scenario.rollback {
				wantCompleted, wantFailed = 0, 1
			}
			if task.Status != domain.TaskStatusRunning || task.CompletedObjects != wantCompleted || task.FailedObjects != wantFailed {
				t.Fatalf("unexpected task counters: %+v", task)
			}
		})
	}
}

func TestMigrationRefusesSourceBucketMismatch(t *testing.T) {
	f := newMixedMigrationFixture(t, 1)
	f.exec(t, "UPDATE migration_task_items SET source_bucket = ? WHERE task_id = ?", "old-bucket", f.taskID)
	item := f.claim(t)
	if err := f.uc.processItem(f.ctx, item); err == nil {
		t.Fatal("expected a stale bucket binding to fail")
	}
	original, ok := f.src.objects[item.SourceKey]
	if !ok || len(f.dst.objects) != 0 {
		t.Fatalf("bucket mismatch modified storage: source exists=%v, targets=%d", ok, len(f.dst.objects))
	}
	if got := f.readFile(t, uint64(item.StorageObjectID+100)); got != original {
		t.Fatalf("downloaded %q, want %q", got, original)
	}
}
