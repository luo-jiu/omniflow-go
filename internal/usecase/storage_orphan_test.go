package usecase

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"io/fs"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/config"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/storage"
)

type testRecoveryStore struct {
	storage.ObjectStorage
	data []byte
	open func(storage.RecoveryObject)
}

func (s *testRecoveryStore) OpenRecoveryObject(_ context.Context, obj storage.RecoveryObject) (io.ReadCloser, error) {
	if s.open != nil {
		s.open(obj)
	}
	return io.NopCloser(bytes.NewReader(s.data)), nil
}

func TestRecoveryImageRequiresRasterBytesAndMatchingCatalog(t *testing.T) {
	buf := new(bytes.Buffer)
	if err := png.Encode(buf, image.NewGray(image.Rect(0, 0, 2, 1))); err != nil {
		t.Fatal(err)
	}
	st := &testRecoveryStore{data: buf.Bytes()}
	good := storage.RecoveryObject{ID: 32, ContentLength: int64(buf.Len())}
	result, err := readRecoveryFile(t.Context(), st, good, true)
	if err != nil || result.Extension != "png" || result.ContentType != "image/png" || !bytes.Equal(buf.Bytes(), result.Bytes) {
		t.Fatalf("invalid recovery: %v", err)
	}
	wrong := good
	wrong.ChecksumSha256 = "bad"
	if _, err := readRecoveryFile(t.Context(), st, wrong, true); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	st.data = []byte("<svg onload='test'/>")
	good.ContentLength = int64(len(st.data))
	if _, err := readRecoveryFile(t.Context(), st, good, true); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	bin, err := readRecoveryFile(t.Context(), st, good, false)
	if err != nil || bin.Extension != "bin" || bin.ContentType != "application/octet-stream" {
		t.Fatal(err)
	}
	for _, key := range []string{"libraries/43/other.png", "libraries/42/../43/x", "/a", "../x", ""} {
		if recoveryKeyInScope(key, 42) {
			t.Fatalf("accepted %q", key)
		}
	}
}

func TestRecoveryRechecksBindingAndAccess(t *testing.T) {
	for _, mode := range []string{"ok", "rebound", "relocked"} {
		t.Run(mode, func(t *testing.T) {
			sqlDB, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer sqlDB.Close()
			db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{DisableAutomaticPing: true})
			if err != nil {
				t.Fatal(err)
			}
			buf := new(bytes.Buffer)
			if err := png.Encode(buf, image.NewGray(image.Rect(0, 0, 2, 1))); err != nil {
				t.Fatal(err)
			}
			cols := []string{"id", "provider", "bucket", "object_key", "version_id", "etag", "checksum_sha256", "content_length"}
			rows := func() *sqlmock.Rows {
				return sqlmock.NewRows(cols).AddRow(31, "test", "bucket", "libraries/42/photo", nil, nil, nil, buf.Len())
			}
			scope := `SELECT .* FROM "storage_objects" WHERE .*library_id = .*content_length BETWEEN 1 AND .*NOT EXISTS .*node_files .*storage_object_id = storage_objects.id.*NOT EXISTS .*upload_sessions .*status = 'pending'.*provider = .*`
			mock.ExpectQuery(scope+`"storage_objects"."deleted_at" IS NULL ORDER BY CASE WHEN .*LIMIT`).WithArgs(42, recoverySizeLimit, "test", 64).WillReturnRows(rows())
			recheck := rows()
			if mode == "rebound" {
				recheck = sqlmock.NewRows(cols)
			}
			mock.ExpectQuery(scope+`id = .*"storage_objects"."deleted_at" IS NULL ORDER BY content_length ASC, id ASC LIMIT`).WithArgs(42, recoverySizeLimit, "test", 31, 64).WillReturnRows(recheck)
			auth := &directoryContentTestAuthorizer{}
			st := &testRecoveryStore{data: buf.Bytes(), open: func(obj storage.RecoveryObject) {
				if obj.Bucket != "bucket" || obj.ID != 31 || obj.ObjectKey != "libraries/42/photo" {
					t.Fatalf("bad locator: %#v", obj)
				}
				if mode == "relocked" {
					auth.version.Add(1)
				}
			}}
			reg := storage.NewStorageRegistry()
			_, err = reg.Reload(&config.StorageConfig{DefaultProvider: "test", Providers: map[string]config.ProviderConfig{"test": {Type: "MINIO", Endpoint: "unused", Bucket: "bucket"}}}, func(string, config.ProviderConfig) (storage.ObjectStorage, func(), error) { return st, nil, nil })
			if err != nil {
				t.Fatal(err)
			}
			u := &DirectoryUseCase{authorizer: auth, nodes: &NodeUseCase{nodes: repository.NewNodeRepository(db)}, registry: reg}
			got, err := u.RecoverStorageOrphan(t.Context(), actor.Actor{Kind: actor.KindUser, ID: "7"}, 42, "test", true)
			if e := mock.ExpectationsWereMet(); e != nil {
				t.Fatal(e)
			}
			switch mode {
			case "rebound":
				if !errors.Is(err, ErrNotFound) || len(got.Bytes) != 0 {
					t.Fatal(err)
				}
			case "relocked":
				if !errors.Is(err, authz.ErrLibraryLocked) || len(got.Bytes) != 0 {
					t.Fatal(err)
				}
			default:
				if err != nil || got.ObjectID != 31 || !bytes.Equal(got.Bytes, buf.Bytes()) {
					t.Fatal(err)
				}
			}
		})
	}
}
