package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/repository/postgres/impl/txctx"
)

// 使用实际事务管理器核对提交与回滚，SQL 驱动由 sqlmock 替代。
func TestMutationTransactionContract(t *testing.T) {
	type mutation interface {
		withinMutationTx(context.Context, bool, func(context.Context) error) error
	}
	mutations := map[string]func(repository.Transactor) mutation{
		"node":                 func(tx repository.Transactor) mutation { return &NodeUseCase{tx: tx} },
		"tag":                  func(tx repository.Transactor) mutation { return &TagUseCase{tx: tx} },
		"library":              func(tx repository.Transactor) mutation { return &LibraryUseCase{tx: tx} },
		"user":                 func(tx repository.Transactor) mutation { return &UserUseCase{tx: tx} },
		"user_preference":      func(tx repository.Transactor) mutation { return &UserPreferenceUseCase{tx: tx} },
		"browser_bookmark":     func(tx repository.Transactor) mutation { return &BrowserBookmarkUseCase{tx: tx} },
		"browser_file_mapping": func(tx repository.Transactor) mutation { return &BrowserFileMappingUseCase{tx: tx} },
	}
	failure := errors.New("mutation failed")
	txFailure := errors.New("transaction failed")
	for name, newUsecase := range mutations {
		t.Run(name+"/execute_without_tx", func(t *testing.T) {
			calls := 0
			err := newUsecase(nil).withinMutationTx(t.Context(), false, func(ctx context.Context) error {
				calls++
				if ctx != t.Context() {
					t.Error("caller context changed")
				}
				return failure
			})
			if calls != 1 || err != failure {
				t.Fatalf("calls=%d, error=%v", calls, err)
			}
		})
		t.Run(name+"/preview_without_tx", func(t *testing.T) {
			err := newUsecase(nil).withinMutationTx(t.Context(), true, func(context.Context) error {
				t.Fatal("preview ran without a transaction manager")
				return nil
			})
			if !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("expected ErrInvalidArgument, got %v", err)
			}
		})
		for mode, dryRun := range map[string]bool{"execute_cancelled": false, "preview_cancelled": true} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				tx := &fakeTransactor{}
				err := newUsecase(tx).withinMutationTx(ctx, dryRun, func(txCtx context.Context) error {
					cancel()
					return txCtx.Err()
				})
				if tx.calls != 1 || err != context.Canceled {
					t.Fatalf("calls=%d, error=%v", tx.calls, err)
				}
			})
		}
		for _, tc := range []struct {
			mode                string
			dryRun              bool
			err                 error
			beginErr, commitErr error
		}{
			{mode: "execute"},
			{mode: "preview", dryRun: true},
			{mode: "execute_error", err: failure},
			{mode: "preview_error", dryRun: true, err: failure},
			{mode: "execute_begin_error", beginErr: txFailure},
			{mode: "preview_begin_error", dryRun: true, beginErr: txFailure},
			{mode: "commit_error", commitErr: txFailure},
		} {
			t.Run(name+"/"+tc.mode, func(t *testing.T) {
				db, mock, err := sqlmock.New()
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { db.Close() })
				gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{DisableAutomaticPing: true})
				if err != nil {
					t.Fatal(err)
				}
				usecase := newUsecase(repository.NewTransactor(gdb))
				wantCalls, wantErr := 1, tc.err
				mock.ExpectBegin().WillReturnError(tc.beginErr)
				if tc.beginErr != nil {
					wantCalls, wantErr = 0, tc.beginErr
				} else if tc.dryRun || tc.err != nil {
					mock.ExpectRollback()
				} else {
					mock.ExpectCommit().WillReturnError(tc.commitErr)
					wantErr = tc.commitErr
				}
				calls := 0
				type callerKey struct{}
				ctx := context.WithValue(t.Context(), callerKey{}, name)
				err = usecase.withinMutationTx(ctx, tc.dryRun, func(ctx context.Context) error {
					calls++
					if _, ok := txctx.FromContext(ctx); !ok || ctx.Value(callerKey{}) != name {
						t.Error("missing transaction or caller context in callback")
					}
					return tc.err
				})
				if calls != wantCalls || !errors.Is(err, wantErr) {
					t.Errorf("calls=%d, error=%v, want %d calls and %v", calls, err, wantCalls, wantErr)
				}
				if err := mock.ExpectationsWereMet(); err != nil {
					t.Error(err)
				}
			})
		}
	}
}
