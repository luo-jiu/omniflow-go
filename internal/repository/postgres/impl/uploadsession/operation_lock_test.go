package repository

import (
	"context"
	"errors"
	"testing"

	"omniflow-go/internal/repository/postgres/impl/txctx"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestEmptyFileOperationLockRequiresTransaction(t *testing.T) {
	pool, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{
		DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewUploadSessionRepository(db)
	lock := func(ctx context.Context) error {
		return repo.LockEmptyFileOperation(ctx, "a:b", "c")
	}
	if err := lock(t.Context()); !errors.Is(err, gorm.ErrInvalidTransaction) {
		t.Fatalf("auto-commit must not release the lock before the lookup: %v", err)
	}
	failure := errors.New("lock interrupted")
	for _, want := range []error{nil, failure} {
		mock.ExpectBegin()
		mock.ExpectExec("SET TRANSACTION ISOLATION LEVEL READ COMMITTED").WillReturnResult(sqlmock.NewResult(0, 0))
		stmt := mock.ExpectExec("SELECT pg_advisory_xact_lock(hashtextextended($1, 0))").WithArgs("upload:empty:3:a:b:c")
		if want != nil {
			stmt.WillReturnError(want)
			mock.ExpectRollback()
		} else {
			stmt.WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
		}
		if err := txctx.NewGormTransactor(db).WithinTx(t.Context(), lock); !errors.Is(err, want) {
			t.Fatalf("lock returned %v, want %v", err, want)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
