package usecase

import (
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	domainnode "omniflow-go/internal/domain/node"
)

func TestCopyTaskCountsActualStreamAndCommitsWithNodes(t *testing.T) {
	for _, tc := range []string{"success", "receipt-write-failure", "upload-failure"} {
		t.Run(tc, func(t *testing.T) {
			u, mock, store := newCopyTest(t)
			cmd := CopyNodeCommand{LibraryID: 3, TargetLibraryID: 3, NodeID: 9, ParentID: 10}
			tracker := copyTaskTracker{u: u, ctx: t.Context(), lastFlush: time.Now().Add(time.Minute),
				task: domainnode.CopyTask{ActorID: "user:42", OperationID: uuid.NewString(), State: "running"}}
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT .* FROM "libraries".*FOR SHARE`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(3))
			expectCopyPlan(mock)
			expectCopyCreate(mock, false)
			store.fail = tc == "upload-failure"
			if !store.fail {
				final := mock.ExpectExec(`UPDATE "node_copy_tasks" SET`)
				if tc == "success" {
					final.WillReturnResult(sqlmock.NewResult(0, 1))
				} else {
					final.WillReturnError(errors.New("receipt storage unavailable"))
				}
			}
			if tc == "success" {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			_, err := u.copyNode(t.Context(), cmd, &tracker)
			if (err == nil) != (tc == "success") || tracker.task.TotalBytes != 5 || tracker.task.TransferredBytes != 5 || tracker.task.TotalFiles != 1 || (tracker.task.CompletedFiles == 1) == store.fail {
				t.Fatalf("err=%v task=%+v", err, tracker.task)
			}
			if tc != "success" && store.deletes != 1 {
				t.Fatal("object survived rolled back metadata")
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCopyTaskReplayNeverReopensAnOperation(t *testing.T) {
	for _, status := range []string{"completed", "failed", "running", "commit-won", "different-input"} {
		t.Run(status, func(t *testing.T) {
			u, mock, store := newCopyTest(t)
			id := uuid.NewString()
			cmd := CopyNodeCommand{LibraryID: 3, TargetLibraryID: 3, NodeID: 9, ParentID: 10, Actor: actor.Actor{Kind: actor.KindUser, ID: "42"}}
			mock.ExpectBegin()
			mock.ExpectQuery(`INSERT INTO "node_copy_tasks".*ON CONFLICT DO NOTHING`).WillReturnRows(sqlmock.NewRows([]string{"created_at"}))
			mock.ExpectCommit()
			hash := copyTaskFingerprint(cmd)
			if status == "different-input" {
				hash = "different"
			}
			storedState := status
			if status == "commit-won" {
				storedState = "running"
			}
			mock.ExpectQuery(`SELECT .* FROM "node_copy_tasks"`).WillReturnRows(sqlmock.NewRows([]string{
				"actor_id", "operation_id", "request_hash", "source_library_id", "target_library_id", "state", "created_at",
			}).AddRow("user:42", id, hash, 3, 3, storedState, time.Now().Add(-4*time.Minute)))
			winningState := "failed"
			if storedState == "running" {
				var updated int64 = 1
				if status == "commit-won" {
					updated = 0
					winningState = "completed"
				}
				mock.ExpectBegin()
				mock.ExpectExec(`UPDATE "node_copy_tasks" SET .*"state".* WHERE .*"state".*"created_at" <=`).WillReturnResult(sqlmock.NewResult(0, updated))
				mock.ExpectCommit()
				mock.ExpectQuery(`SELECT .* FROM "node_copy_tasks"`).WillReturnRows(sqlmock.NewRows([]string{"operation_id", "state"}).AddRow(id, winningState))
			}
			row, err := u.StartCopyTask(t.Context(), cmd, id)
			if status == "different-input" && !errors.Is(err, ErrConflict) {
				t.Fatal(err)
			}
			if status != "different-input" && (err != nil || row.OperationID != id) {
				t.Fatalf("%+v %v", row, err)
			}
			if storedState == "running" && row.State != winningState {
				t.Fatal(row)
			}
			if store.uploads != 0 {
				t.Fatal("replayed copy created an object")
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCopyTaskConcealsLockedLibraryOnListAndRead(t *testing.T) {
	u, mock, _ := newCopyTest(t)
	locker := authz.NewLibraryUnlocks()
	u.authorizer = authz.NewLibraryAuthorizerWithAccessLocks(copyLibraryPolicies{3: {OwnerID: 42}, 4: {OwnerID: 42, PublicKey: []byte{1}, Version: 1}}, locker)
	principal := actor.Actor{Kind: actor.KindUser, ID: "42"}
	op := uuid.NewString()
	rows := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"operation_id", "source_library_id", "target_library_id", "display_name", "state"}).AddRow(op, 3, 4, "private.txt", "completed")
	}
	mock.ExpectQuery(`SELECT .* FROM "node_copy_tasks"`).WillReturnRows(rows())
	list, err := u.CopyTasks(t.Context(), principal, false)
	if err != nil || len(list) != 0 {
		t.Fatalf("%+v %v", list, err)
	}
	mock.ExpectQuery(`SELECT .* FROM "node_copy_tasks"`).WillReturnRows(rows())
	task, err := u.CopyTask(t.Context(), principal, op)
	if !errors.Is(err, authz.ErrLibraryLocked) || task.DisplayName != "" {
		t.Fatalf("%+v %v", task, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
