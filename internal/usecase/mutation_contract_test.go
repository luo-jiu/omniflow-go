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
	for name, newUsecase := range mutations {
		t.Run(name+"/preview_without_tx", func(t *testing.T) {
			err := newUsecase(nil).withinMutationTx(t.Context(), true, func(context.Context) error {
				t.Fatal("preview ran without a transaction manager")
				return nil
			})
			if !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("expected ErrInvalidArgument, got %v", err)
			}
		})
		for _, tc := range []struct {
			mode   string
			dryRun bool
			err    error
		}{
			{"execute", false, nil},
			{"preview", true, nil},
			{"execute_error", false, failure},
			{"preview_error", true, failure},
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
				mock.ExpectBegin()
				if tc.dryRun || tc.err != nil {
					mock.ExpectRollback()
				} else {
					mock.ExpectCommit()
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
				if calls != 1 || !errors.Is(err, tc.err) {
					t.Errorf("calls=%d, error=%v, want 1 call and %v", calls, err, tc.err)
				}
				if err := mock.ExpectationsWereMet(); err != nil {
					t.Error(err)
				}
			})
		}
	}
}
