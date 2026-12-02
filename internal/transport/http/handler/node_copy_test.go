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

func TestCopyNodeBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, test := range []struct {
		body, query string
		status      int
	}{
		{`{"libraryId":3,"parentId":10,"name":"a.txt","recursive":true,"conflictPolicy":"auto_rename"}`, "true", 500},
		{`{"libraryId":3,"targetLibraryId":7,"parentId":10}`, "false", 500},
		{`{"libraryId":3,"targetLibraryId":0,"parentId":10}`, "true", 400},
		{`{"libraryId":3}`, "true", 400},
		{`{"libraryId":3,"parentId":10,"conflictPolicy":"replace"}`, "false", 400},
		{`{"libraryId":3,"parentId":10}`, "invalid", 400},
	} {
		r := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(r)
		ctx.Request = httptest.NewRequest("POST", "/api/v1/nodes/9/copy?dryRun="+test.query, strings.NewReader(test.body))
		ctx.Request.Header.Set("Content-Type", "application/json")
		ctx.Params = gin.Params{{Key: "nodeId", Value: "9"}}
		NewNodeHandler(nil).CopyNode(ctx)
		if r.Code != test.status {
			t.Fatalf("%s: %d %s", test.body, r.Code, r.Body)
		}
		if test.query == "true" && r.Header().Get(dryRunHeaderKey) != "true" {
			t.Fatal("missing dry run header")
		}
		var body map[string]any
		if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil || body["code"] == nil || body["message"] == nil {
			t.Fatalf("invalid envelope: %s", r.Body)
		}
	}
}

// 使用真实 TCP 连接验证 Gin writer 对 net/http 写入期限的设置。
func TestCopyNodeOutlivesServerWriteTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{
		DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	const defaultTimeout = 40 * time.Millisecond
	const delay = 4 * defaultTimeout
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT .* FROM "nodes" .*FOR SHARE`).WithArgs(9, 3, 1).
		WillDelayFor(delay).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectRollback()
	handler := NewNodeHandler(usecase.NewNodeUseCase(repository.NewNodeRepository(gdb), repository.NewTransactor(gdb), nil, nil))
	router := gin.New()
	router.POST("/nodes/:nodeId/copy", handler.CopyNode)
	router.POST("/ordinary", func(ctx *gin.Context) {
		time.Sleep(delay)
		ctx.String(http.StatusOK, "late response")
	})
	server := httptest.NewUnstartedServer(router)
	server.Config.WriteTimeout = defaultTimeout
	server.Start()
	t.Cleanup(server.Close)

	client := server.Client()
	client.Timeout = 5 * time.Second
	response, err := client.Post(server.URL+"/nodes/9/copy", "application/json", strings.NewReader(`{"libraryId":3,"parentId":10}`))
	if err != nil {
		t.Fatalf("lost copy response after the default write deadline: %v", err)
	}
	defer response.Body.Close()
	var body struct{ Code string }
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil || response.StatusCode != http.StatusNotFound || body.Code == "" {
		t.Fatalf("missing expected copy receipt: %v, HTTP %d, code %q", err, response.StatusCode, body.Code)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}

	ordinary, err := client.Post(server.URL+"/ordinary", "text/plain", nil)
	if err == nil {
		ordinary.Body.Close()
		t.Fatal("ordinary route returned a response after its write deadline")
	}
}
