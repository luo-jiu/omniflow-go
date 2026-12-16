package usecase

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/config"
	domainsession "omniflow-go/internal/domain/uploadsession"
	"omniflow-go/internal/storage"
)

func TestStreamingUploadRequiresExplicitFixedDestination(t *testing.T) {
	valid := InitUploadSessionCommand{Streaming: true, StrictParent: true, ParentID: 10, StorageProvider: "test"}
	for _, mutate := range []func(*InitUploadSessionCommand){
		func(c *InitUploadSessionCommand) { c.Streaming = false },
		func(c *InitUploadSessionCommand) { c.FileSize = -1 },
		func(c *InitUploadSessionCommand) { c.FileSize = 1 },
		func(c *InitUploadSessionCommand) { c.StrictParent = false },
		func(c *InitUploadSessionCommand) { c.ParentID = 0 },
		func(c *InitUploadSessionCommand) { c.StorageProvider = " " },
	} {
		cmd := valid
		mutate(&cmd)
		if _, err := planUploadSession(cmd, 0); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("accepted invalid stream %+v: %v", cmd, err)
		}
	}
	for _, size := range []int64{0, 32 * uploadMiB} {
		plan, err := planUploadSession(valid, size)
		if err != nil || plan.mode != "multipart" || plan.totalParts != 0 || plan.partSize != max(16*uploadMiB, size) {
			t.Fatalf("plan=%+v err=%v", plan, err)
		}
	}
}

func streamingRows(operation any) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "actor_id", "library_id", "parent_id", "strict_parent", "file_name", "status", "expires_at", "mode", "part_size", "file_size", "storage_provider", "minio_upload_id", "storage_key", "client_operation_id"}).
		AddRow("u", "actor", 3, 10, true, "sample.txt", "pending", time.Now().Add(time.Hour), "multipart", 16*uploadMiB, 0, "test", "m", "obj", operation)
}

func TestStreamingUploadSignsWithinCapAndRechecksAccess(t *testing.T) {
	u, mock, store := newUploadPartTest(t)
	authorizer := &uploadStatusAuthorizer{}
	u.authorizer = authorizer
	sign := func(numbers ...int) error {
		mock.ExpectQuery(`SELECT .* FROM "upload_sessions"`).WillReturnRows(streamingRows(nil))
		if numbers[0] == 10000 {
			mock.ExpectBegin()
			mock.ExpectExec(`UPDATE "upload_sessions" SET .*"expires_at"`).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
		}
		_, err := u.SignParts(t.Context(), SignUploadPartsCommand{Actor: actor.Actor{ID: "actor"}, UploadID: "u", PartNumbers: numbers})
		return err
	}
	if err := sign(1, 10001); !errors.Is(err, ErrInvalidArgument) {
		t.Fatal(err)
	}
	if err := sign(10000); err != nil {
		t.Fatal(err)
	}
	denied := errors.New("permission revoked")
	authorizer.err = denied
	if err := sign(2); !errors.Is(err, denied) {
		t.Fatal(err)
	}
	if !slices.Equal(store.signed, []int{10000}) || len(authorizer.calls) != 3 || authorizer.calls[2].action != authz.ActionUpload {
		t.Fatal("invalid batch or revoked upload was signed")
	}
}

func TestStreamingUploadRejectsInvalidFinalSizeBeforeClaim(t *testing.T) {
	u, mock, _ := newUploadPartTest(t)
	for _, size := range []int64{-1, 0, 16*uploadMiB + 1, 160000*uploadMiB + 1} {
		mock.ExpectQuery(`SELECT .* FROM "upload_sessions"`).WillReturnRows(streamingRows(nil))
		_, err := u.Complete(t.Context(), CompleteUploadSessionCommand{Actor: actor.Actor{ID: "actor"}, UploadID: "u", FileSize: size, Parts: []CompletedPart{{1, "a"}}})
		if !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("accepted %d bytes with one part: %v", size, err)
		}
	}
}

type streamObjectStore struct {
	completionObjectStorage
	stored  []storage.MultipartUploadPart
	listErr error
}

func (s *streamObjectStore) ListParts(context.Context, string, string) ([]storage.MultipartUploadPart, error) {
	return s.stored, s.listErr
}
func (s *streamObjectStore) InitiateMultipartUpload(context.Context, string, string) (string, error) {
	return "m", nil
}

func TestStreamingUploadChecksStoredLayoutBeforeMerge(t *testing.T) {
	const chunk = directUploadDefaultPartSizeBytes
	session := domainsession.UploadSession{Mode: "multipart", FileSize: chunk + 3, PartSize: chunk, StorageKey: "obj", MinioUploadID: "m"}
	manifest, err := normalizeCompletedParts(session, []CompletedPart{{2, "b"}, {1, "a"}})
	if err != nil {
		t.Fatal(err)
	}
	good := []storage.MultipartUploadPart{{PartNumber: 1, ETag: `"a"`, Size: chunk}, {PartNumber: 2, ETag: "b", Size: 3}}
	for _, mutate := range []func([]storage.MultipartUploadPart){
		func(p []storage.MultipartUploadPart) { p[0].PartNumber = 2 },
		func(p []storage.MultipartUploadPart) { p[1].ETag = "changed" },
		func(p []storage.MultipartUploadPart) { p[1].Size = 0 },
		func(p []storage.MultipartUploadPart) { p[0].Size--; p[1].Size++ },
	} {
		s := &streamObjectStore{stored: slices.Clone(good)}
		mutate(s.stored)
		if err := completeStreamingObject(t.Context(), s, session, manifest); !errors.Is(err, ErrInvalidArgument) || s.gotParts != nil {
			t.Fatalf("merged invalid layout %+v: %v", s.stored, err)
		}
	}
	s := &streamObjectStore{stored: good[:1]}
	if err := completeStreamingObject(t.Context(), s, session, manifest); !errors.Is(err, ErrInvalidArgument) || s.gotParts != nil {
		t.Fatal("merged missing tail")
	}
	s.stored = good
	s.statInfo.Size = chunk + 2
	if err := completeStreamingObject(t.Context(), s, session, manifest); !errors.Is(err, ErrInvalidArgument) || !slices.Equal(s.gotParts, manifest) {
		t.Fatal("accepted incorrect final HEAD")
	}
	s.gotParts = nil
	s.listErr = errors.New("expired multipart id")
	s.statErr = fs.ErrNotExist
	if err := completeStreamingObject(t.Context(), s, session, manifest); !errors.Is(err, s.listErr) {
		t.Fatalf("missing object after list failure: %v", err)
	}
	s.statErr = nil
	s.statInfo.Size = chunk + 3
	if err := completeStreamingObject(t.Context(), s, session, manifest); err != nil || s.gotParts != nil {
		t.Fatalf("failed to resume after merge: %v", err)
	}
}

func TestStreamingUploadCompleteCommitsVerifiedSizeAndReplaysReceipt(t *testing.T) {
	u, mock := newUploadStatusTest(t, nil)
	u.registry = storage.NewStorageRegistry()
	store := &streamObjectStore{stored: []storage.MultipartUploadPart{{PartNumber: 1, ETag: "tag", Size: 5}}}
	store.statInfo.Size = 5
	store.bucket = "test"
	_, err := u.registry.Reload(&config.StorageConfig{DefaultProvider: "test", Providers: map[string]config.ProviderConfig{"test": {Type: "MINIO", Endpoint: "unused.invalid", Bucket: "test"}}}, func(string, config.ProviderConfig) (storage.ObjectStorage, func(), error) { return store, nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	principal := actor.Actor{ID: "actor"}
	expectCopyView(mock, 10, 2, false)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT .* FROM "nodes".*FOR SHARE`).WillReturnRows(copyNodeRows(10, 2, 3, false))
	mock.ExpectQuery(`INSERT INTO "upload_sessions"`).WithArgs(sqlmock.AnyArg(), 3, 10, "actor", sqlmock.AnyArg(), "sample.txt", 0, sqlmock.AnyArg(), "test", "multipart", "m", 16*uploadMiB, sqlmock.AnyArg(), "pending", nil, nil, nil, nil, true).WillReturnRows(sqlmock.NewRows([]string{"created_at", "updated_at"}).AddRow(time.Now(), time.Now()))
	mock.ExpectCommit()
	plan, err := u.Init(t.Context(), InitUploadSessionCommand{Actor: principal, LibraryID: 3, ParentID: 10, StrictParent: true, FileName: "sample.txt", StorageProvider: "test", Streaming: true})
	if err != nil || !plan.Streaming || plan.Mode != "multipart" || plan.TotalParts != 0 || plan.PartSize != 16*uploadMiB {
		t.Fatalf("init=%+v err=%v", plan, err)
	}
	cmd := CompleteUploadSessionCommand{Actor: principal, UploadID: "u", ClientOperationID: "operation", FileSize: 5, Parts: []CompletedPart{{1, "tag"}}}
	mock.ExpectQuery(`SELECT .* FROM "upload_sessions"`).WillReturnRows(streamingRows(nil))
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT .* FROM "upload_sessions".*FOR UPDATE`).WillReturnRows(streamingRows(nil))
	mock.ExpectExec(`UPDATE "upload_sessions" SET .*"client_operation_id"`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	expectCopyView(mock, 10, 2, false)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT .* FROM "upload_sessions".*FOR UPDATE`).WillReturnRows(streamingRows("operation"))
	expectCopyCreateAt(mock, false, 20, 10, 3, true)
	mock.ExpectExec(`UPDATE "upload_sessions" SET .*"file_size"=.*"status"=`).
		WithArgs(sqlmock.AnyArg(), int64(20), sqlmock.AnyArg(), sqlmock.AnyArg(), int64(5), "committed", sqlmock.AnyArg(), "u", "pending", "operation").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	node, err := u.Complete(t.Context(), cmd)
	if err != nil || node.ID != 20 || node.FileSize != 5 || len(store.gotParts) != 1 {
		t.Fatalf("node=%+v err=%v", node, err)
	}
	store.gotParts = nil
	mock.ExpectQuery(`SELECT .* FROM "upload_sessions"`).WillReturnRows(sqlmock.NewRows([]string{"id", "actor_id", "library_id", "status", "expires_at", "client_operation_id", "completed_node_id", "completion_result", "file_size"}).AddRow("u", "actor", 3, "committed", time.Now().Add(time.Hour), "operation", 20, `{"id":20,"fileSize":5}`, 5))
	replay, err := u.Complete(t.Context(), cmd)
	if err != nil || replay.ID != node.ID || len(store.gotParts) != 0 {
		t.Fatalf("replay=%+v err=%v", replay, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
