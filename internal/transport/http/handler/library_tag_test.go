package handler

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/transport/http/middleware"
	"omniflow-go/internal/usecase"
)

func newLibraryTagHTTPTest(t *testing.T) (*TagHandler, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	return NewTagHandler(usecase.NewTagUseCase(repository.NewTagRepository(gdb), repository.NewTransactor(gdb), authz.NewAllowAll())), mock
}

func libraryTagHTTPContext(method, path, body string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	r := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(r)
	ctx.Request = httptest.NewRequest(method, path, strings.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set(middleware.ActorKey, actor.Actor{ID: "7", Kind: actor.KindUser})
	ctx.Params = gin.Params{{Key: "tagId", Value: "25"}}
	return ctx, r
}

func TestLibraryTagHTTPPageAndInvalidFilters(t *testing.T) {
	h, mock := newLibraryTagHTTPTest(t)
	for _, query := range []string{"libraryId=0", "libraryId=3&ids=1,0", "libraryId=3&limit=101", "libraryId=3&enabled=true", "libraryId=3&enabled=2"} {
		ctx, r := libraryTagHTTPContext("GET", "/api/v1/tags?"+query, "")
		h.ListTags(ctx)
		if r.Code != 400 {
			t.Fatalf("accepted %s: %d %s", query, r.Code, r.Body.String())
		}
	}
	mock.ExpectQuery(`SELECT .* FROM "tags"`).WillReturnRows(sqlmock.NewRows([]string{"id", "library_id", "name"}).AddRow(25, 3, "测试"))
	mock.ExpectQuery(`SELECT .* FROM "tags" .*EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	ctx, r := libraryTagHTTPContext("GET", "/api/v1/tags?libraryId=3&limit=10&keyword=%E6%B5%8B&enabled=1", "")
	h.ListTags(ctx)
	if r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body.String())
	}
	var response struct {
		Data struct {
			Entries []struct {
				LibraryID uint64 `json:"libraryId"`
			}
			HasMore bool `json:"hasMore"`
		}
	}
	if json.Unmarshal(r.Body.Bytes(), &response) != nil || len(response.Data.Entries) != 1 || response.Data.Entries[0].LibraryID != 3 || response.Data.HasMore {
		t.Fatal(r.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLibraryTagHTTPCreateAndPartialNullDryRun(t *testing.T) {
	h, mock := newLibraryTagHTTPTest(t)
	mock.ExpectBegin()
	mock.ExpectQuery(`INSERT INTO "tags" .*RETURNING "id"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(25))
	mock.ExpectQuery(`SELECT .* FROM "tags"`).WillReturnRows(sqlmock.NewRows([]string{"id", "library_id", "name", "dimension", "enabled"}).AddRow(25, 3, "测试", "自定义", true))
	mock.ExpectCommit()
	ctx, r := libraryTagHTTPContext("POST", "/api/v1/tags", `{"libraryId":3,"name":"测试","dimension":"自定义"}`)
	h.CreateTag(ctx)
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"libraryId":3`) {
		t.Fatalf("%d %s", r.Code, r.Body.String())
	}
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT .* FROM "tags" .*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id", "library_id", "name", "enabled"}).AddRow(25, 3, "测试", true))
	mock.ExpectExec(`UPDATE "tags" SET "description"=\$1,"enabled"=\$2,"text_color"=\$3,"updated_at"=\$4 WHERE`).WithArgs(nil, false, nil, sqlmock.AnyArg(), uint64(25), uint64(3), "resource").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT .* FROM "tags"`).WillReturnRows(sqlmock.NewRows([]string{"id", "library_id", "name", "enabled"}).AddRow(25, 3, "测试", false))
	mock.ExpectRollback()
	ctx, r = libraryTagHTTPContext("PUT", "/api/v1/tags/25?dryRun=true", `{"libraryId":3,"description":null,"textColor":null,"enabled":0}`)
	h.UpdateTag(ctx)
	if r.Code != 200 || r.Header().Get(dryRunHeaderKey) != "true" || !strings.Contains(r.Body.String(), `"dryRun":true`) {
		t.Fatalf("%d %s", r.Code, r.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
