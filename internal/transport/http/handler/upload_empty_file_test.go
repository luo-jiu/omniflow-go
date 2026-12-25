package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/transport/http/middleware"
	"omniflow-go/internal/usecase"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const emptyFileBody = `{"clientOperationId":"ef1-1798140000000-1234567890abcdef1234567890abcdef","libraryId":3,"parentId":9,"name":"笔记.草稿","ext":"","storageProvider":"local"}`

func TestEmptyFileHTTPStatus(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{DisableAutomaticPing: true, Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	tx, auth := repository.NewTransactor(gdb), authz.NewAllowAll()
	nodes := usecase.NewNodeUseCase(repository.NewNodeRepository(gdb), tx, auth, nil)
	h := NewUploadHandler(usecase.NewUploadSessionUseCase(repository.NewUploadSessionRepository(gdb), tx, nodes, nil, auth, nil, nil))

	for _, tc := range []struct {
		age         time.Duration
		call        gin.HandlerFunc
		status      int
		code, state string
	}{
		{0, h.ReconcileEmptyFile, 200, SuccessCode, "uncommitted"},
		{25 * time.Hour, h.ReconcileEmptyFile, 200, SuccessCode, "unknown"},
		{25 * time.Hour, h.CreateEmptyFile, 410, ClientErrorCode, ""},
		{0, h.ReconcileEmptyFile, 500, ServiceErrorCode, ""},
	} {
		body := strings.Replace(emptyFileBody, "1798140000000", strconv.FormatInt(time.Now().Add(-tc.age).UnixMilli(), 10), 1)
		var want map[string]any
		if err := json.Unmarshal([]byte(body), &want); err != nil {
			t.Fatal(err)
		}
		mock.ExpectBegin()
		mock.ExpectExec("SET TRANSACTION ISOLATION LEVEL READ COMMITTED").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 1))
		q := mock.ExpectQuery(`SELECT .* FROM "upload_sessions"`).WithArgs("user:42", "internal:empty:"+want["clientOperationId"].(string), 1)
		if tc.status == 500 {
			q.WillReturnError(errors.New("synthetic lookup failure"))
		} else {
			q.WillReturnRows(sqlmock.NewRows([]string{"id"}))
		}
		if tc.status == 200 {
			mock.ExpectCommit()
			want["state"], want["replayed"] = tc.state, false
		} else {
			mock.ExpectRollback()
			want = nil
		}

		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		ctx.Set(middleware.ActorKey, actor.Actor{Kind: actor.KindUser, ID: "42"})
		tc.call(ctx)
		var got struct {
			Code string         `json:"code"`
			Data map[string]any `json:"data"`
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
		if json.Unmarshal(rec.Body.Bytes(), &got) != nil || rec.Code != tc.status || got.Code != tc.code || !reflect.DeepEqual(got.Data, want) {
			t.Fatalf("expected HTTP %d %s, got %d %s", tc.status, tc.state, rec.Code, rec.Body.String())
		}
	}
}

func TestEmptyFileHTTPRejectsAmbiguousRequests(t *testing.T) {
	h := NewUploadHandler(nil)
	replace := func(from, to string) string { return strings.Replace(emptyFileBody, from, to, 1) }
	for _, tc := range []struct{ name, body string }{
		{"not object", "[]"},
		{"missing ext", replace(`"ext":"",`, "")},
		{"null ext", replace(`"ext":""`, `"ext":null`)},
		{"duplicate", replace(`"parentId":9`, `"parentId":6,"parentId":9`)},
		{"wrong case", replace(`"parentId"`, `"parentID"`)},
		{"extra field", replace("{", `{"dryRun":true,`)},
		{"parent zero", replace(`"parentId":9`, `"parentId":0`)},
		{"invalid library", replace(`"libraryId":3`, `"libraryId":"3"`)},
		{"blank name", replace("笔记.草稿", " ")},
		{"bad encoding", replace("笔记.草稿", "\xff")},
		{"no provider", replace("local", "")},
		{"trailing JSON", emptyFileBody + "{}"},
		{"too large", strings.Repeat(" ", 16<<10) + emptyFileBody},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkEmptyFileRejection(t, h.CreateEmptyFile, "?dryRun=true", tc.body, "true")
			checkEmptyFileRejection(t, h.ReconcileEmptyFile, "", tc.body, "")
		})
	}
	for _, query := range []string{"?dryRun", "?dryRun=false", "?dry_run=true", "?dryRun=true&dryRun=false", "?dryRun=%"} {
		checkEmptyFileRejection(t, h.CreateEmptyFile, query, emptyFileBody, "")
	}
	checkEmptyFileRejection(t, h.ReconcileEmptyFile, "?dryRun=true", emptyFileBody, "")
}

func checkEmptyFileRejection(t *testing.T, handler gin.HandlerFunc, query, body, header string) {
	t.Helper()
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/"+query, strings.NewReader(body))
	ctx.Set(middleware.RequestIDKey, "test-request")
	handler(ctx)
	var result Result
	if json.Unmarshal(rec.Body.Bytes(), &result) != nil || rec.Code != 400 || result.Code != ClientErrorCode ||
		result.RequestID != "test-request" || result.Data != nil || rec.Header().Get(dryRunHeaderKey) != header ||
		rec.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("invalid request was not rejected consistently: query=%q status=%d", query, rec.Code)
	}
}
