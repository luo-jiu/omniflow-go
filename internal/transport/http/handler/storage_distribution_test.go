package handler

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/usecase"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

type distributionReadAccess struct{ locked bool }

func (a *distributionReadAccess) Authorize(_ context.Context, _ actor.Actor, resource authz.Resource, action authz.Action) error {
	if resource.ID != "3" || resource.Kind != "library" || action != authz.ActionRead {
		return authz.ErrPermissionDenied
	}
	if a.locked {
		return authz.ErrLibraryLocked
	}
	return nil
}

func TestStorageDistributionHTTP(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	access := &distributionReadAccess{}
	h := NewMigrationHandler(usecase.NewMigrationUseCase(repository.NewMigrationRepository(gdb), nil, access, nil, nil, nil))
	router := gin.New()
	router.GET("/libraries/:libraryId/storage-distribution", h.StorageDistribution)
	cols := []string{"provider", "bucket", "file_count", "total_bytes", "unknown_size_file_count", "subfolder_count"}
	for _, tc := range []struct {
		name, query, check string
		rows               *sqlmock.Rows
		locked             bool
		status             int
	}{
		{"empty", "&groupBy=bucket", `"byBucket":[],"subfolderCount":0`, sqlmock.NewRows(cols).AddRow("", "", 0, 0, 0, 0), false, 200},
		{"only folders", "&groupBy=bucket", `"byBucket":[],"subfolderCount":2`, sqlmock.NewRows(cols).AddRow("", "", 0, 0, 0, 2), false, 200},
		{"unknown size", "&groupBy=bucket", `"unknownSizeFileCount":1`, sqlmock.NewRows(cols).AddRow("", "", 2, 4, 1, 0), false, 200},
		{"missing or foreign node", "&groupBy=bucket", "", sqlmock.NewRows(cols), false, 404},
		{"locked", "&groupBy=bucket", "LIBRARY_LOCKED", nil, true, 423},
		{"invalid grouping", "&groupBy=all", "", nil, false, 400},
		{"legacy provider shape", "", "\"file_count\":2", sqlmock.NewRows([]string{"provider", "file_count", "total_bytes"}).AddRow("mac", 2, 7), false, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			access.locked = tc.locked
			if tc.rows != nil {
				expect := mock.ExpectQuery("WITH RECURSIVE sub AS")
				if tc.query == "&groupBy=bucket" {
					expect.WithArgs(18, 3, 3, 18, 3, 3)
				} else {
					expect.WithArgs(18, 3, 3, 3, 3)
				}
				expect.WillReturnRows(tc.rows)
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest("GET", "/libraries/3/storage-distribution?nodeId=18"+tc.query, nil))
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.check) {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
