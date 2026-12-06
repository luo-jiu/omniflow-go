package repository

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestRecordStreamedBytesOnlyAddsToRunningTask(t *testing.T) {
	conn, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{SkipDefaultTransaction: true})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewMigrationRepository(db)
	const update = `UPDATE "migration_tasks" SET "transferred_bytes"=transferred_bytes + $1,"updated_at"=$2 WHERE id = $3 AND status = $4`
	for _, active := range []bool{true, false} {
		affected := int64(0)
		if active {
			affected = 1
		}
		mock.ExpectExec(update).WithArgs(128, sqlmock.AnyArg(), "task", "running").
			WillReturnResult(sqlmock.NewResult(0, affected))
		err = repo.RecordStreamedBytes(context.Background(), "task", 128)
		if (active && err != nil) || (!active && !errors.Is(err, ErrConflict)) {
			t.Fatalf("running=%v: %v", active, err)
		}
	}
	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
