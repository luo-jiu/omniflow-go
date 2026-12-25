package usecase

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/config"
	"omniflow-go/internal/storage"
)

func emptyFileFixture(age time.Duration) CreateEmptyFileCommand {
	return CreateEmptyFileCommand{
		Actor:             actor.Actor{Kind: actor.KindUser, ID: "42"},
		ClientOperationID: fmt.Sprintf("ef1-%d-%s", time.Now().Add(-age).UnixMilli(), strings.Repeat("a", 32)),
		Name:              "sample", Ext: "txt", StorageProvider: "test", ParentID: 10, LibraryID: 3,
	}
}

func expectEmptyFileLock(m sqlmock.Sqlmock, cmd CreateEmptyFileCommand) {
	m.ExpectBegin()
	m.ExpectExec("SET TRANSACTION ISOLATION LEVEL READ COMMITTED").WillReturnResult(sqlmock.NewResult(0, 0))
	m.ExpectExec("SELECT pg_advisory_xact_lock").
		WithArgs("upload:empty:7:user:42:internal:empty:" + cmd.ClientOperationID).
		WillReturnResult(sqlmock.NewResult(0, 1))
}

func expectEmptyFileLookup(m sqlmock.Sqlmock, cmd CreateEmptyFileCommand) *sqlmock.ExpectedQuery {
	expectEmptyFileLock(m, cmd)
	return m.ExpectQuery(`SELECT .* FROM "upload_sessions" .*"actor_id" = .*"client_operation_id" =`).
		WithArgs("user:42", "internal:empty:"+cmd.ClientOperationID, 1)
}

const emptyFileSnapshot = `{"id":20,"name":"sample","ext":"txt","type":"file","parentId":10,"libraryId":3,"mimeType":"text/plain; charset=utf-8","storageProvider":"test","storageBucket":"bucket","storageKey":"libraries/3/fixture.txt"}`

func emptyFileReceipt(cmd CreateEmptyFileCommand, receipt string, expires time.Time) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "actor_id", "client_operation_id", "status", "library_id", "parent_id", "strict_parent", "storage_provider", "storage_key", "file_name", "mode", "file_size", "part_size", "content_type", "completed_node_id", "completion_result", "completed_at", "expires_at"}).
		AddRow("empty:fixture", "user:42", "internal:empty:"+cmd.ClientOperationID, "committed", 3, cmd.ParentID, true, "test", "libraries/3/fixture.txt", "sample.txt", "single", 0, 1, emptyFileContentType, 20, receipt, time.Now(), expires)
}

func TestEmptyFileReconcileAndReplay(t *testing.T) {
	for _, tc := range []struct {
		name  string
		age   time.Duration
		state string
	}{
		{"missing", 0, "uncommitted"}, {"oldMissing", 25 * time.Hour, "unknown"},
		{"expired", 8 * 24 * time.Hour, "unknown"}, {"oldCommitted", 2 * 24 * time.Hour, "committed"},
		{"previewExisting", 0, "validated"}, {"replay", 0, "committed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			auth := &uploadStatusAuthorizer{}
			u, m := newUploadStatusTest(t, auth)
			cmd := emptyFileFixture(tc.age)
			rows := sqlmock.NewRows([]string{"id"})
			if tc.name != "missing" && tc.name != "oldMissing" {
				expires := time.Now().Add(time.Hour)
				if tc.name == "expired" {
					expires = time.Now().Add(-time.Hour)
				}
				rows = emptyFileReceipt(cmd, emptyFileSnapshot, expires)
			}
			expectEmptyFileLookup(m, cmd).WillReturnRows(rows)
			action := u.ReconcileEmptyFile
			if tc.name == "previewExisting" || tc.name == "replay" {
				action = u.CreateEmptyFile
			}
			cmd.DryRun = tc.name == "previewExisting"
			if cmd.DryRun {
				m.ExpectRollback()
			} else {
				m.ExpectCommit()
			}
			got, err := action(t.Context(), cmd)
			if err != nil || got.State != tc.state || got.Replayed != (tc.state == "committed") || (got.Node != nil) != got.Replayed {
				t.Fatalf("result=%+v err=%v", got, err)
			}
			if len(auth.calls) != 2 || auth.calls[0].action != authz.ActionRead || auth.calls[1].action != authz.ActionWrite || auth.calls[1].resource.ID != "3" {
				t.Fatal(auth.calls)
			}
			if tc.name == "oldMissing" {
				expectEmptyFileLookup(m, cmd).WillReturnRows(sqlmock.NewRows([]string{"id"}))
				m.ExpectRollback()
				if _, err := u.CreateEmptyFile(t.Context(), cmd); !errors.Is(err, ErrExpired) {
					t.Fatal(err)
				}
			}
			if err := m.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestEmptyFileUncertainReceiptCannotBecomeANewWrite(t *testing.T) {
	for _, tc := range []struct{ name, receipt string }{
		{"readFailure", ""}, {"malformed", "{"}, {"empty", "{}"},
		{"wrongNode", strings.Replace(emptyFileSnapshot, `"id":20`, `"id":21`, 1)},
		{"selfParent", strings.Replace(emptyFileSnapshot, `"parentId":10`, `"parentId":20`, 1)},
		{"wrongParent", strings.Replace(emptyFileSnapshot, `"parentId":10`, `"parentId":11`, 1)},
		{"nonempty", strings.Replace(emptyFileSnapshot, "}", `,"fileSize":1}`, 1)},
		{"wrongType", strings.Replace(emptyFileSnapshot, `"type":"file"`, `"type":"dir"`, 1)},
		{"wrongProvider", strings.Replace(emptyFileSnapshot, `"storageProvider":"test"`, `"storageProvider":"other"`, 1)},
		{"unbound", strings.Replace(emptyFileSnapshot, "libraries/3/fixture.txt", "", 1)},
		{"inferredBucket", strings.Replace(emptyFileSnapshot, "}", `,"storageBucketInferred":true}`, 1)},
		{"differentParameters", emptyFileSnapshot},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, m := newUploadStatusTest(t, authz.NewAllowAll())
			cmd := emptyFileFixture(0)
			if tc.name == "differentParameters" {
				cmd.Ext = "md"
			}
			if tc.name == "selfParent" {
				cmd.ParentID = 20
			}
			q := expectEmptyFileLookup(m, cmd)
			if tc.receipt == "" {
				q.WillReturnError(context.DeadlineExceeded)
			} else {
				q.WillReturnRows(emptyFileReceipt(cmd, tc.receipt, time.Now().Add(time.Hour)))
			}
			m.ExpectRollback()
			if out, err := u.CreateEmptyFile(t.Context(), cmd); err == nil || out.Node != nil || out.State != "" {
				t.Fatalf("out=%+v err=%v", out, err)
			}
			if err := m.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

type emptyFileReadOnly struct{}

func (emptyFileReadOnly) Authorize(_ context.Context, _ actor.Actor, _ authz.Resource, action authz.Action) error {
	if action == authz.ActionRead {
		return nil
	}
	return authz.ErrPermissionDenied
}

func TestEmptyFileRejectsUnauthenticatedOrInvalidScope(t *testing.T) {
	cmd := emptyFileFixture(0)
	u, m := newUploadStatusTest(t, nil)
	if _, err := u.CreateEmptyFile(t.Context(), cmd); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	anonymous := cmd
	anonymous.Actor = actor.Anonymous()
	if _, err := u.CreateEmptyFile(t.Context(), anonymous); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	for _, authorizer := range []authz.Authorizer{&uploadStatusAuthorizer{err: authz.ErrPermissionDenied}, emptyFileReadOnly{}} {
		u.authorizer = authorizer
		for _, action := range []func(context.Context, CreateEmptyFileCommand) (EmptyFileResult, error){u.CreateEmptyFile, u.ReconcileEmptyFile} {
			expectEmptyFileLock(m, cmd)
			m.ExpectRollback()
			if _, err := action(t.Context(), cmd); !errors.Is(err, authz.ErrPermissionDenied) {
				t.Fatal(err)
			}
		}
	}
	for _, modify := range []func(*CreateEmptyFileCommand){
		func(c *CreateEmptyFileCommand) { c.ClientOperationID = "ordinary" },
		func(c *CreateEmptyFileCommand) {
			c.ClientOperationID = emptyFileFixture(-6 * time.Minute).ClientOperationID
		},
		func(c *CreateEmptyFileCommand) { c.ParentID = 0 },
		func(c *CreateEmptyFileCommand) { c.Ext = "a/b" },
		func(c *CreateEmptyFileCommand) { c.StorageProvider = "" },
	} {
		bad := cmd
		modify(&bad)
		if _, err := u.CreateEmptyFile(t.Context(), bad); !errors.Is(err, ErrInvalidArgument) {
			t.Fatal(err)
		}
	}
	u.tx = nil
	if _, err := u.CreateEmptyFile(t.Context(), cmd); !errors.Is(err, ErrInvalidArgument) {
		t.Fatal(err)
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestEmptyFileReceiptIsPrivateToEmptyFileOperations(t *testing.T) {
	u, m := newUploadStatusTest(t, authz.NewAllowAll())
	cmd := emptyFileFixture(0)
	op := "internal:empty:" + cmd.ClientOperationID
	if _, err := u.Complete(t.Context(), CompleteUploadSessionCommand{UploadID: "empty:fixture", ClientOperationID: op, Actor: cmd.Actor}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	// 即使普通请求的账号字段和操作号均碰巧匹配，也不能跨用途重放。
	m.ExpectQuery(`SELECT .* FROM "upload_sessions"`).WillReturnRows(emptyFileReceipt(cmd, emptyFileSnapshot, time.Now().Add(time.Hour)))
	res, err := u.ReconcileCompletion(t.Context(), cmd.Actor, op)
	if err != nil || res.State != "unknown" || res.Node != nil {
		t.Fatalf("out=%+v err=%v", res, err)
	}

	// 正常用户 ID 为纯数字。即使模拟相同账号字段，已提交记录仍不可续传或撤销。
	sameID := actor.Actor{Kind: actor.KindUser, ID: "user:42"}
	for range 3 {
		m.ExpectQuery(`SELECT .* FROM "upload_sessions"`).WillReturnRows(emptyFileReceipt(cmd, emptyFileSnapshot, time.Now().Add(time.Hour)))
	}
	if _, err := u.SignParts(t.Context(), SignUploadPartsCommand{Actor: sameID, UploadID: "empty:fixture", PartNumbers: []int{1}}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, err := u.ListParts(t.Context(), sameID, "empty:fixture"); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, err := u.Renew(t.Context(), sameID, "empty:fixture"); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	m.ExpectBegin()
	m.ExpectQuery(`SELECT .* FROM "upload_sessions".*FOR UPDATE`).WillReturnRows(emptyFileReceipt(cmd, emptyFileSnapshot, time.Now().Add(time.Hour)))
	m.ExpectCommit()
	if err := u.Abort(t.Context(), sameID, "empty:fixture"); err != nil {
		t.Fatal(err)
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

type emptyFileMockStore struct {
	storage.ObjectStorage
	t                  *testing.T
	key                string
	put, head, deleted int
	scenario           string
}

func (s *emptyFileMockStore) Bucket() string { return "bucket" }
func (s *emptyFileMockStore) Upload(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	s.put++
	body, err := io.ReadAll(r)
	deadline, limited := ctx.Deadline()
	if !limited || time.Until(deadline) > 15*time.Second || err != nil || key != s.key || len(body) != 0 || size != 0 || mime != emptyFileContentType {
		s.t.Fatal("invalid or unbounded upload")
	}
	if s.scenario == "putTimeout" {
		return context.DeadlineExceeded
	}
	if s.scenario == "cancelled" {
		return context.Canceled
	}
	return nil
}
func (s *emptyFileMockStore) StatObject(_ context.Context, key string) (storage.ObjectInfo, error) {
	s.head++
	if key != s.key || s.put != 1 {
		s.t.Fatal("unexpected HEAD")
	}
	if s.scenario == "wrongSize" {
		return storage.ObjectInfo{Size: 1}, nil
	}
	return storage.ObjectInfo{}, nil
}
func (s *emptyFileMockStore) Delete(ctx context.Context, key string) error {
	s.deleted++
	if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil || key != s.key || s.put != 1 {
		s.t.Fatal("unexpected cleanup")
	}
	return nil
}

type emptyFileArg func(driver.Value) bool

func (f emptyFileArg) Match(v driver.Value) bool { return f(v) }

func TestEmptyFilePublicationBoundary(t *testing.T) {
	for _, scenario := range []string{"execute", "preview", "putTimeout", "cancelled", "wrongSize", "commitUnknown"} {
		t.Run(scenario, func(t *testing.T) {
			u, m := newUploadStatusTest(t, authz.NewAllowAll())
			auditLog := &captureAuditSink{}
			u.auditLog = auditLog
			store := &emptyFileMockStore{t: t, scenario: scenario}
			u.registry = storage.NewStorageRegistry()
			_, err := u.registry.Reload(&config.StorageConfig{DefaultProvider: "test", Providers: map[string]config.ProviderConfig{"test": {Type: "MINIO", Endpoint: "unused.invalid", Bucket: "bucket"}}}, func(string, config.ProviderConfig) (storage.ObjectStorage, func(), error) { return store, nil, nil })
			if err != nil {
				t.Fatal(err)
			}
			cmd := emptyFileFixture(0)
			cmd.DryRun = scenario == "preview"
			expectEmptyFileLookup(m, cmd).WillReturnRows(sqlmock.NewRows([]string{"id"}))
			m.ExpectQuery(`SELECT .* FROM "nodes".*FOR SHARE`).WillReturnRows(copyNodeRows(10, 2, 3, false))
			objects := sqlmock.NewRows([]string{"id", "provider", "bucket", "object_key"})
			keyArg := emptyFileArg(func(v driver.Value) bool {
				key, ok := v.(string)
				if !ok || !strings.HasPrefix(key, "libraries/3/") || !strings.HasSuffix(key, ".txt") || store.put != 0 {
					return false
				}
				store.key = key
				objects.AddRow(6, "test", "bucket", key)
				return true
			})
			anyArg := sqlmock.AnyArg()
			m.ExpectQuery(`INSERT INTO "upload_sessions"`).WithArgs(anyArg, 3, 10, "user:42", keyArg, "sample.txt", 0, emptyFileContentType, "test", "single", nil, 1, anyArg, "pending", nil, nil, nil, nil, true).
				WillReturnRows(sqlmock.NewRows([]string{"created_at", "updated_at"}).AddRow(time.Now(), time.Now()))
			m.ExpectExec(`UPDATE "upload_sessions" SET .*"client_operation_id"`).WillReturnResult(sqlmock.NewResult(0, 1))
			failedObject := scenario == "putTimeout" || scenario == "cancelled" || scenario == "wrongSize"
			lost := errors.New("lost commit reply")
			if failedObject {
				m.ExpectRollback()
			} else {
				expectCopyView(m, 10, 2, false)
				// 同级锁不能跨过 PUT / HEAD。预演两者均不执行。
				m.ExpectExec("SELECT pg_advisory_xact_lock").WithArgs(emptyFileArg(func(v driver.Value) bool {
					return v == "nodes:name:3:10" && ((cmd.DryRun && store.put == 0 && store.head == 0) || (!cmd.DryRun && store.put == 1 && store.head == 1))
				})).WillReturnResult(sqlmock.NewResult(0, 1))
				m.ExpectQuery(`SELECT .* FROM "nodes"`).WillReturnRows(copyNodeRows(10, 2, 3, false))
				m.ExpectQuery(`SELECT .* FROM "nodes"`).WillReturnRows(sqlmock.NewRows([]string{"id", "sort_order"}))
				m.ExpectQuery(`SELECT count\(\*\) FROM "nodes"`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
				m.ExpectQuery(`INSERT INTO "nodes"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(20))
				m.ExpectQuery(`INSERT INTO "storage_objects"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(6))
				m.ExpectQuery(`INSERT INTO "node_files"`).WillReturnRows(sqlmock.NewRows([]string{"file_id"}).AddRow(20))
				for range 2 {
					m.ExpectQuery(`SELECT .* FROM "nodes"`).WillReturnRows(copyNodeRows(20, 10, 3, true))
				}
				m.ExpectQuery(`SELECT .* FROM "node_files"`).WillReturnRows(sqlmock.NewRows([]string{"file_id", "storage_object_id", "file_size", "mime_type"}).AddRow(20, 6, 0, emptyFileContentType))
				m.ExpectQuery(`SELECT .* FROM "storage_objects"`).WillReturnRows(objects)
				if cmd.DryRun {
					m.ExpectRollback()
				} else {
					m.ExpectExec(`UPDATE "upload_sessions" SET .*"file_size"=.*"status"=`).WillReturnResult(sqlmock.NewResult(0, 1))
					commit := m.ExpectCommit()
					if scenario == "commitUnknown" {
						commit.WillReturnError(lost)
					}
				}
			}
			got, err := u.CreateEmptyFile(t.Context(), cmd)
			switch {
			case failedObject:
				if err == nil || store.deleted != 1 || got.Node != nil {
					t.Fatalf("out=%+v err=%v deleted=%d", got, err, store.deleted)
				}
			case scenario == "commitUnknown":
				if !errors.Is(err, lost) || store.deleted != 0 || got.Node != nil {
					t.Fatalf("out=%+v err=%v", got, err)
				}
			case cmd.DryRun:
				if err != nil || got.State != "validated" || got.Node != nil || store.deleted != 0 {
					t.Fatalf("out=%+v err=%v", got, err)
				}
			default:
				if err != nil || got.State != "committed" || got.Replayed || got.Node == nil || got.Node.StorageKey != store.key || store.deleted != 0 {
					t.Fatalf("out=%+v err=%v", got, err)
				}
			}
			if err == nil {
				if len(auditLog.events) != 1 || auditLog.events[0].Metadata["dry_run"] != cmd.DryRun {
					t.Fatal(auditLog.events)
				}
			} else if len(auditLog.events) != 0 {
				t.Fatal(auditLog.events)
			}
			if err := m.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
