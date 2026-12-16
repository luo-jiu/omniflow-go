package usecase

import (
	"context"
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"omniflow-go/internal/actor"
	"omniflow-go/internal/config"
	domainsession "omniflow-go/internal/domain/uploadsession"
	"omniflow-go/internal/storage"
)

func TestNewUploadPlan(t *testing.T) {
	const (
		mib = int64(1 << 20)
		gib = 1024 * mib
	)
	for _, tc := range []struct {
		size, configured, partSize int64
		count                      int
		mode                       string
	}{
		{1, 0, 1, 1, "single"},
		{16 * mib, 32 * mib, 16 * mib, 1, "single"},
		{16*mib + 1, 10 * mib, 16 * mib, 2, "multipart"},
		{6 * gib, 10 * mib, 16 * mib, 384, "multipart"},
		{6 * gib, 24 * mib, 24 * mib, 256, "multipart"},
		{6 * gib, math.MaxInt64, 5 * gib, 2, "multipart"},
		{160000 * mib, 0, 16 * mib, 10000, "multipart"},
		{160000*mib + 1, 0, 17 * mib, 9412, "multipart"},
		{50000 * gib, 0, 5 * gib, 10000, "multipart"},
	} {
		p, err := newUploadPlan(tc.size, tc.configured)
		if err != nil || p.mode != tc.mode || p.partSize != tc.partSize || p.totalParts != tc.count {
			t.Errorf("size=%d cfg=%d: plan=%+v err=%v", tc.size, tc.configured, p, err)
		}
	}
	for _, size := range []int64{-1, 0, 50000*gib + 1, math.MaxInt64} {
		if _, err := newUploadPlan(size, 0); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("size=%d: %v", size, err)
		}
	}
}

func TestUploadCompleteValidatesWholePlan(t *testing.T) {
	s := domainsession.UploadSession{Mode: domainsession.ModeMultipart, FileSize: 33, PartSize: 16}
	a, b, c := CompletedPart{1, "a"}, CompletedPart{2, "b"}, CompletedPart{3, " c "}
	for _, parts := range [][]CompletedPart{
		nil, {a, b}, {a, b, c, c}, {a, b, b}, {a, b, {4, "d"}}, {a, b, {3, " "}}, {{0, "a"}, b, c},
	} {
		if _, err := normalizeCompletedParts(s, parts); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("%+v: %v", parts, err)
		}
	}
	parts, err := normalizeCompletedParts(s, []CompletedPart{b, c, a})
	if err != nil || len(parts) != 3 || parts[2].ETag != "c" || parts[0].PartNumber != 1 {
		t.Fatalf("parts=%+v err=%v", parts, err)
	}
}

type uploadPartStore struct {
	fakeObjectStorage
	signed   []int
	abortErr error
	deleted  int
}

func (s *uploadPartStore) PresignedUploadPart(_ context.Context, _, _ string, n int, _ time.Duration) (string, error) {
	s.signed = append(s.signed, n)
	return "signed", nil
}

func (s *uploadPartStore) AbortMultipartUpload(context.Context, string, string) error {
	return s.abortErr
}

func (s *uploadPartStore) Delete(context.Context, string) error {
	s.deleted++
	return nil
}

func newUploadPartTest(t *testing.T) (*UploadSessionUseCase, sqlmock.Sqlmock, *uploadPartStore) {
	t.Helper()
	u, mock := newUploadStatusTest(t, nil)
	u.registry = storage.NewStorageRegistry()
	store := &uploadPartStore{}
	_, err := u.registry.Reload(&config.StorageConfig{DefaultProvider: "test", Providers: map[string]config.ProviderConfig{
		"test": {Type: "MINIO", Endpoint: "unused.invalid", Bucket: "test"},
	}}, func(string, config.ProviderConfig) (storage.ObjectStorage, func(), error) { return store, nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return u, mock, store
}

func pendingUploadRows(expiry time.Time) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "actor_id", "library_id", "status", "expires_at", "mode", "part_size", "file_size", "storage_provider", "minio_upload_id", "storage_key"}).
		AddRow("u", "actor", 3, "pending", expiry, "multipart", 16, 33, "test", "m", "obj")
}

func TestUploadSignsOnlyPlannedParts(t *testing.T) {
	u, mock, store := newUploadPartTest(t)
	sign := func(numbers []int) error {
		_, err := u.SignParts(context.Background(), SignUploadPartsCommand{Actor: actor.Actor{ID: "actor"}, UploadID: "u", PartNumbers: numbers})
		return err
	}
	mock.ExpectQuery(`SELECT .* FROM "upload_sessions"`).WillReturnRows(pendingUploadRows(time.Now().Add(time.Hour)))
	if err := sign([]int{1, 4}); !errors.Is(err, ErrInvalidArgument) || len(store.signed) > 0 {
		t.Fatalf("invalid batch signed %v, err=%v", store.signed, err)
	}
	mock.ExpectQuery(`SELECT .* FROM "upload_sessions"`).WillReturnRows(pendingUploadRows(time.Now().Add(time.Hour)))
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "upload_sessions" SET .*"expires_at"`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	if err := sign([]int{3, 1}); err != nil || !slices.Equal(store.signed, []int{3, 1}) {
		t.Fatalf("retry subset %v, err=%v", store.signed, err)
	}
}

func TestUploadSweepRetriesFailedAbortBeforeDeletingSession(t *testing.T) {
	u, mock, store := newUploadPartTest(t)
	for _, abortErr := range []error{context.DeadlineExceeded, nil} {
		store.abortErr = abortErr
		mock.ExpectQuery(`SELECT .* FROM "upload_sessions"`).WillReturnRows(pendingUploadRows(time.Now().Add(-time.Hour)))
		mock.ExpectBegin()
		mock.ExpectExec(`UPDATE "upload_sessions" SET .*"client_operation_id"`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		if abortErr == nil {
			mock.ExpectBegin()
			mock.ExpectExec(`DELETE FROM "upload_sessions".*"client_operation_id"`).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
		}
		u.sweepExpired()
		if abortErr != nil && store.deleted != 0 {
			t.Fatal("cleanup proceeded after abort failure")
		}
	}
	if store.deleted != 1 {
		t.Fatalf("deletions=%d", store.deleted)
	}
}
