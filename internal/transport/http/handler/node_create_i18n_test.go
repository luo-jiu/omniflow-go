package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"omniflow-go/internal/repository"
	"omniflow-go/internal/transport/http/middleware"
	"omniflow-go/internal/usecase"
)

func TestCreateNodeReturnsCompatibleNameConflict(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	parent := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "library_id", "node_type"}).AddRow(9, 3, 0)
	}
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT .* FROM "nodes"`).WillReturnRows(parent())
	mock.ExpectQuery(`SELECT .* FROM "nodes"`).WillReturnRows(parent())
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs("nodes:name:3:9").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT .* FROM "nodes"`).WillReturnRows(parent())
	mock.ExpectQuery(`SELECT .* FROM "nodes"`).WillReturnRows(sqlmock.NewRows([]string{"id", "sort_order"}))
	mock.ExpectQuery(`SELECT count\(\*\) FROM "nodes"`).WithArgs(3, 1, "中文目录", 9).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectRollback()

	node := NewNodeHandler(usecase.NewNodeUseCase(repository.NewNodeRepository(gdb), repository.NewTransactor(gdb), nil, nil))
	router := gin.New()
	router.Use(middleware.RequestID())
	router.POST("/api/v1/nodes", node.CreateNode)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/nodes?dryRun=true",
		strings.NewReader(`{"libraryId":3,"parentId":9,"name":"中文目录","type":0}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Language", "en-US")
	req.Header.Set("X-Request-ID", "mkdir-conflict")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)

	var body Result
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != http.StatusConflict || body.Code != "A000001" || body.Reason != "NODE_NAME_CONFLICT" ||
		body.Message != "同一目录下已存在同名节点" || body.Data != nil || body.RequestID != "mkdir-conflict" ||
		recorder.Header().Get(dryRunHeaderKey) != "true" {
		t.Fatalf("unexpected conflict response: %d %s", recorder.Code, recorder.Body)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
