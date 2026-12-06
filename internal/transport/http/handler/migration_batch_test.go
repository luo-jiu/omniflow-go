package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/config"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/storage"
	"omniflow-go/internal/usecase"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

type batchMigrationAccess struct{ locked bool }

func (a *batchMigrationAccess) Authorize(_ context.Context, _ actor.Actor, resource authz.Resource, action authz.Action) error {
	if resource.ID != "3" || resource.Kind != "library" || action != authz.ActionWrite {
		return authz.ErrPermissionDenied
	}
	if a.locked {
		return authz.ErrLibraryLocked
	}
	return nil
}

type batchMigrationTarget struct{ storage.ObjectStorage }

func (s *batchMigrationTarget) Bucket() string { return "test" }

func TestEnqueueMigrationBatchHTTP(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	access := &batchMigrationAccess{}
	registry := storage.NewStorageRegistry()
	_, err = registry.Reload(&config.StorageConfig{DefaultProvider: "dst", Providers: map[string]config.ProviderConfig{
		"dst": {Type: "MINIO", Endpoint: "example.invalid", Bucket: "test"},
	}}, func(string, config.ProviderConfig) (storage.ObjectStorage, func(), error) {
		return &batchMigrationTarget{}, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	h := NewMigrationHandler(usecase.NewMigrationUseCase(repository.NewMigrationRepository(gdb), registry, access, nil,
		repository.NewTransactor(gdb), nil))
	const path = "/api/v1/migration/tasks/batch"
	r.POST(path, h.EnqueueBatch)
	for _, tc := range []struct {
		name, query, roots string
		locked             bool
		status             int
	}{
		{"preview", "?dryRun=true", "[10,11]", false, 200},
		{"locked", "?dryRun=true", "[10,11]", true, 423},
		{"no roots", "", "[]", false, 400},
		{"invalid ID", "", "[1,-1]", false, 400},
		{"invalid dry-run", "?dryRun=nope", "[10,11]", false, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			access.locked = tc.locked
			if tc.status == 200 {
				mock.ExpectQuery("WITH RECURSIVE roots AS").WithArgs("[10,11]", 3, 3, 3, 3, "dst").
					WillReturnRows(sqlmock.NewRows([]string{"root_id", "storage_object_id", "content_length"}).
						AddRow(10, 78, 20).AddRow(11, nil, nil))
			}
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, path+tc.query, strings.NewReader(
				`{"libraryId":3,"rootNodeIds":`+tc.roots+`,"targetProvider":"dst"}`))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			if tc.status == 200 && (rec.Header().Get(dryRunHeaderKey) != "true" ||
				!strings.Contains(rec.Body.String(), `"dryRun":true,"result":{"plannedBytes":20,"plannedObjects":1,"tasks":[]}`)) {
				t.Fatal(rec.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
