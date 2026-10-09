package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/usecase"
)

func TestUpdateNodeConditionalHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, scenario := range []struct {
		name   string
		status int
	}{
		{"execute", 200}, {"dry-run", 200}, {"stale", 409}, {"missing", 404}, {"file", 400},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent)})
			if err != nil {
				t.Fatal(err)
			}
			u := usecase.NewNodeUseCase(repository.NewNodeRepository(gdb), repository.NewTransactor(gdb), nil, nil, nil)
			stamp := time.Date(2026, 10, 1, 0, 0, 0, 123456000, time.UTC)
			if scenario.name == "stale" {
				stamp = stamp.Add(time.Microsecond)
			}
			nodeType := 0
			if scenario.name == "file" {
				nodeType = 1
			}
			rows := sqlmock.NewRows([]string{"id", "library_id", "node_type", "built_in_type", "archive_mode", "updated_at"})
			if scenario.name != "missing" {
				rows.AddRow(9, 3, nodeType, "COMIC", false, stamp)
			}
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT .* FROM "nodes" .*FOR UPDATE`).WithArgs(int64(9), int64(3), 1).WillReturnRows(rows)
			if scenario.status == 200 {
				mock.ExpectExec(`UPDATE "nodes" SET`).WithArgs(true, sqlmock.AnyArg(), int64(9), int64(3)).WillReturnResult(sqlmock.NewResult(0, 1))
			}
			if scenario.name == "execute" {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			path := "/api/v1/nodes/9"
			if scenario.name == "dry-run" {
				path += "?dryRun=true"
			}
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPut, path, strings.NewReader(`{"libraryId":3,"expectedUpdatedAt":"2026-10-01T00:00:00.123456Z","requireDirectory":true,"archiveMode":1}`))
			ctx.Request.Header.Set("Content-Type", "application/json")
			ctx.Params = gin.Params{{Key: "nodeId", Value: "9"}}
			NewNodeHandler(u).UpdateNode(ctx)
			if recorder.Code != scenario.status {
				t.Fatalf("got %d %s", recorder.Code, recorder.Body.String())
			}
			var body map[string]any
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body["code"] == nil || body["message"] == nil {
				t.Fatalf("missing response envelope: %#v", body)
			}
			if scenario.name == "execute" && body["data"] != nil {
				t.Fatalf("legacy response changed: %#v", body)
			}
			if scenario.name == "dry-run" && recorder.Header().Get(dryRunHeaderKey) != "true" {
				t.Fatal("missing dry-run header")
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestUpdateNodeRejectsInvalidLibraryScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, body := range []string{`{"libraryId":0}`, `{"libraryId":-1}`, `{"libraryId":9223372036854775808}`} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPut, "/api/v1/nodes/9", strings.NewReader(body))
		ctx.Request.Header.Set("Content-Type", "application/json")
		ctx.Params = gin.Params{{Key: "nodeId", Value: "9"}}
		NewNodeHandler(nil).UpdateNode(ctx)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("accepted invalid scope %s: %d", body, recorder.Code)
		}
	}
}
