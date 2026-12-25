package usecase

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"omniflow-go/internal/config"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/storage"
)

type contentTestStorage struct {
	storage.ObjectStorage
	uploads int
}

func (s *contentTestStorage) Upload(context.Context, string, io.Reader, int64, string) error {
	s.uploads++
	return errors.New("test storage offline")
}

func TestUpdateFileContentDryRunAndPrecondition(t *testing.T) {
	for _, scenario := range []string{"dry-run", "execute", "stale-dry-run", "stale-execute"} {
		t.Run(scenario, func(t *testing.T) {
			sqlDB, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer sqlDB.Close()
			db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{
				DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent),
			})
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				mock.ExpectQuery(`SELECT .* FROM "nodes"`).WillReturnRows(
					sqlmock.NewRows([]string{"id", "library_id", "node_type", "name"}).AddRow(9, 3, 1, "test"))
			}
			mock.ExpectQuery(`SELECT .* FROM "node_files"`).WillReturnRows(sqlmock.NewRows([]string{"file_id"}))
			store := &contentTestStorage{}
			registry := storage.NewStorageRegistry()
			_, err = registry.Reload(&config.StorageConfig{
				DefaultProvider: "test", Providers: map[string]config.ProviderConfig{
					"test": {Type: "MINIO", Endpoint: "localhost:9000", Bucket: "test"},
				},
			}, func(string, config.ProviderConfig) (storage.ObjectStorage, func(), error) { return store, nil, nil })
			if err != nil {
				t.Fatal(err)
			}
			u := &DirectoryUseCase{nodes: &NodeUseCase{nodes: repository.NewNodeRepository(db)}, registry: registry}
			expected := ""
			stale := strings.HasPrefix(scenario, "stale")
			if stale {
				expected = "old"
			}
			dryRun := strings.HasSuffix(scenario, "dry-run")
			_, err = u.UpdateFileContent(context.Background(), UpdateFileContentCommand{
				LibraryID: 3, NodeID: 9, Content: strings.NewReader("hello"), FileSize: 5,
				ExpectedStorageKey: &expected, DryRun: dryRun,
			})
			if stale {
				if !errors.Is(err, ErrConflict) || !errors.Is(err, repository.ErrConflict) {
					t.Fatalf("expected conflict, got %v", err)
				}
			} else if dryRun {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "test storage offline") {
				t.Fatalf("expected storage failure: %v", err)
			}
			wanted := 0
			if !stale && !dryRun {
				wanted = 1
			}
			if store.uploads != wanted {
				t.Fatalf("uploads=%d, want %d", store.uploads, wanted)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// 在上传时取得本次随机键，模拟提交后读到本次版本或另一窗口等长的后续版本。
type receiptContentStore struct {
	storage.ObjectStorage
	rows      *sqlmock.Rows
	readOther bool
	written   string
	deleted   []string
}

func (*receiptContentStore) Bucket() string { return "test" }

func (s *receiptContentStore) Upload(_ context.Context, key string, _ io.Reader, _ int64, _ string) error {
	s.written = key
	if s.readOther {
		key = "concurrent"
	}
	s.rows.AddRow(5, "test", "test", key)
	return nil
}

func (s *receiptContentStore) Delete(_ context.Context, key string) error {
	s.deleted = append(s.deleted, key)
	return nil
}

func TestUpdateFileContentReadBackVersion(t *testing.T) {
	for _, tc := range []struct {
		name                                   string
		conditional, readOther, missing, stale bool
	}{
		{name: "own version", conditional: true},
		{name: "superseded by equal length content", conditional: true, readOther: true},
		{name: "removed before read-back", conditional: true, missing: true},
		{name: "superseded before replacement", conditional: true, stale: true},
		{name: "legacy unconditional", readOther: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes, mock, _ := newCopyTest(t)
			objects := sqlmock.NewRows([]string{"id", "provider", "bucket", "object_key"})
			store := &receiptContentStore{rows: objects, readOther: tc.readOther}
			registry := storage.NewStorageRegistry()
			_, err := registry.Reload(&config.StorageConfig{DefaultProvider: "test", Providers: map[string]config.ProviderConfig{
				"test": {Type: "MINIO", Endpoint: "fixture.invalid", Bucket: "test"},
			}}, func(string, config.ProviderConfig) (storage.ObjectStorage, func(), error) { return store, nil, nil })
			if err != nil {
				t.Fatal(err)
			}
			auditLog := &captureAuditSink{}
			u := &DirectoryUseCase{nodes: nodes, registry: registry, auditLog: auditLog}

			expectCopyView(mock, 9, 2, true)
			binding := func(key string) {
				mock.ExpectQuery(`SELECT .* FROM "node_files"`).WillReturnRows(sqlmock.NewRows([]string{"file_id", "storage_object_id", "file_size"}).AddRow(9, 5, 5))
				rows := sqlmock.NewRows([]string{"id", "provider", "bucket", "object_key"}).AddRow(5, "test", "test", key)
				mock.ExpectQuery(`SELECT .* FROM "storage_objects"`).WillReturnRows(rows)
			}
			mock.ExpectQuery(`SELECT .* FROM "nodes"`).WillReturnRows(copyNodeRows(9, 2, 3, true))
			binding("original")
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT .* FROM "nodes" .*FOR UPDATE`).WillReturnRows(copyNodeRows(9, 2, 3, true))
			if tc.stale {
				binding("concurrent")
				mock.ExpectRollback()
			} else {
				binding("original")
				for _, table := range []string{"storage_objects", "node_files", "nodes"} {
					mock.ExpectExec(`UPDATE "` + table + `"`).WillReturnResult(sqlmock.NewResult(0, 1))
				}
				mock.ExpectCommit()
				if tc.missing {
					mock.ExpectQuery(`SELECT .* FROM "nodes"`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
				} else {
					for range 2 {
						mock.ExpectQuery(`SELECT .* FROM "nodes"`).WillReturnRows(copyNodeRows(9, 2, 3, true))
					}
					mock.ExpectQuery(`SELECT .* FROM "node_files"`).WillReturnRows(sqlmock.NewRows([]string{"file_id", "storage_object_id", "file_size"}).AddRow(9, 5, 5))
					mock.ExpectQuery(`SELECT .* FROM "storage_objects"`).WillReturnRows(objects)
				}
			}

			cmd := UpdateFileContentCommand{LibraryID: 3, NodeID: 9, Content: strings.NewReader("hello"), FileSize: 5}
			if tc.conditional {
				expected := "original"
				cmd.ExpectedStorageKey = &expected
			}
			got, err := u.UpdateFileContent(t.Context(), cmd)
			if e := mock.ExpectationsWereMet(); e != nil {
				t.Fatalf("%v (update: %v)", e, err)
			}
			if tc.stale {
				if !errors.Is(err, ErrConflict) || len(auditLog.events) != 0 || store.written == "" || len(store.deleted) != 1 || store.deleted[0] != store.written {
					t.Fatalf("expected conflict and uncommitted object cleanup, err=%v", err)
				}
				return
			}
			if store.written == "" || len(store.deleted) != 1 || store.deleted[0] != "original" {
				t.Fatalf("unexpected cleanup %v, err=%v", store.deleted, err)
			}
			if len(auditLog.events) != 1 || !auditLog.events[0].Success || auditLog.events[0].Metadata["new_storage_key"] != store.written {
				t.Fatalf("expected one audit event for this write, got %d", len(auditLog.events))
			}
			if tc.conditional && (tc.readOther || tc.missing) {
				if !errors.Is(err, errFileContentReceiptUnknown) || errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) || got.ID != 0 {
					t.Fatalf("superseded version accepted: id=%d, size=%d, err=%v", got.ID, got.FileSize, err)
				}
				return
			}
			want := store.written
			if tc.readOther {
				want = "concurrent"
			}
			if err != nil || got.ID != 9 || got.FileSize != 5 || got.StorageKey != want {
				t.Fatalf("wrong read-back: %+v, %v", got, err)
			}
		})
	}
}
