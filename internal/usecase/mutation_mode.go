package usecase

import (
	"context"
	"errors"
	"fmt"

	"omniflow-go/internal/repository"
)

const (
	executionModeExecute = "execute"
	executionModeDryRun  = "dry-run"
)

var errUsecaseDryRunRollback = errors.New("usecase dry-run rollback")

// 预演与执行共用写入回调。预演必须有事务，回调成功后用专用错误触发回滚。
func runMutationTx(ctx context.Context, tx repository.Transactor, dryRun bool, fn func(context.Context) error) error {
	if tx == nil {
		if dryRun {
			return fmt.Errorf("%w: dry-run requires transaction manager", ErrInvalidArgument)
		}
		return fn(ctx)
	}
	if !dryRun {
		return tx.WithinTx(ctx, fn)
	}

	err := tx.WithinTx(ctx, func(txCtx context.Context) error {
		if err := fn(txCtx); err != nil {
			return err
		}
		return errUsecaseDryRunRollback
	})
	if errors.Is(err, errUsecaseDryRunRollback) {
		return nil
	}
	return err
}

func resolveMutationMode(dryRun bool) string {
	if dryRun {
		return executionModeDryRun
	}
	return executionModeExecute
}
