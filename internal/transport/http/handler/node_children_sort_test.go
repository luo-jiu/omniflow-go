package handler

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http/httptest"
	"strings"
	"testing"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/audit"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/usecase"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func sendChildSort(h *NodeHandler, body, query string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest("PATCH", "/api/v1/nodes/9/children/sort"+query, strings.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Params = gin.Params{{Key: "nodeId", Value: "9"}}
	h.SortChildren(ctx)
	return rec
}

// 非法范围不能被当作省略参数，从而意外重排整个目录。
func TestSortChildrenRejectsInvalidScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewNodeHandler(usecase.NewNodeUseCase(nil, nil, nil, nil))
	const valid = `{"libraryId":3,"by":"name","direction":"asc"`
	for _, tail := range []string{
		`,"nodeIds":null}`, `,"nodeIds":[]}`, `,"nodeIds":[3]}`, `,"nodeIds":[3,3]}`, `,"nodeIds":[0,2]}`,
		`,"nodeIds":[2,9223372036854775808]}`, `,"nodeIds":"2,3"}`, `,"nodeId":[2,3]}`, `} {}`,
	} {
		if rec := sendChildSort(h, valid+tail, "?dryRun=true"); rec.Code != 400 || rec.Header().Get(dryRunHeaderKey) != "true" {
			t.Fatalf("%s got %d %s", tail, rec.Code, rec.Body)
		}
	}
	for _, body := range []string{
		`{"libraryId":3,"by":"name"}`, `{"libraryId":3,"by":"size","direction":"asc"}`,
		`{"libraryId":3,"by":"name","direction":"sideways"}`, `{"by":"name","direction":"asc"}`,
	} {
		if rec := sendChildSort(h, body, ""); rec.Code != 400 {
			t.Fatalf("%s got %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := sendChildSort(h, valid+"}", "?dryRun=invalid"); rec.Code != 400 {
		t.Fatalf("invalid dry-run got %d %s", rec.Code, rec.Body)
	}
}

type childSortAuth struct {
	t             *testing.T
	deny, checked bool
	event         audit.Event
}

func (a *childSortAuth) Authorize(_ context.Context, _ actor.Actor, resource authz.Resource, action authz.Action) error {
	a.checked = true
	if resource.Kind != "library" || resource.ID != "3" || action != authz.ActionWrite {
		a.t.Fatal(resource, action)
	}
	if a.deny {
		return authz.ErrPermissionDenied
	}
	return nil
}

func (a *childSortAuth) Write(_ context.Context, e audit.Event) error {
	a.event = e
	return nil
}

func TestSortChildrenTransaction(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"execute", 200}, {"dry-run", 200}, {"stale", 409}, {"partial-write", 409},
		{"forbidden", 403}, {"missing", 404}, {"file", 400}, {"commit-unknown", 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{DisableAutomaticPing: true})
			if err != nil {
				t.Fatal(err)
			}
			auth := &childSortAuth{t: t, deny: tc.name == "forbidden"}
			h := NewNodeHandler(usecase.NewNodeUseCase(repository.NewNodeRepository(gdb), repository.NewTransactor(gdb), auth, auth))
			if !auth.deny {
				mock.ExpectBegin()
				parent := sqlmock.NewRows([]string{"id", "library_id", "node_type"})
				switch tc.name {
				case "missing":
				case "file":
					parent.AddRow(9, 3, 1)
				default:
					parent.AddRow(9, 3, 0)
				}
				mock.ExpectQuery(`SELECT .* FROM "nodes" .*FOR SHARE`).WithArgs(int64(9), int64(3), 1).WillReturnRows(parent)
				if tc.name != "missing" && tc.name != "file" {
					for _, scope := range []string{"name", "move:children", "move:parent"} {
						mock.ExpectExec("SELECT pg_advisory_xact_lock").WithArgs("nodes:" + scope + ":3:9").WillReturnResult(sqlmock.NewResult(0, 1))
					}
					children := sqlmock.NewRows([]string{"id", "sort_order", "name"}).AddRow(1, 20, "图2").AddRow(5, 10, "图10")
					mock.ExpectQuery(`SELECT .* FROM "nodes" .*FOR UPDATE`).WithArgs(int64(3), int64(9)).WillReturnRows(children)
					if tc.name != "stale" {
						affected := int64(2)
						if tc.name == "partial-write" {
							affected = 1
						}
						mock.ExpectExec("UPDATE nodes AS n SET sort_order = c.sort_order FROM jsonb_to_recordset").
							WithArgs(`[{"id":1,"sort_order":10},{"id":5,"sort_order":20}]`, int64(3), int64(9)).
							WillReturnResult(sqlmock.NewResult(0, affected))
					}
				}
				switch tc.name {
				case "execute":
					mock.ExpectCommit()
				case "commit-unknown":
					mock.ExpectCommit().WillReturnError(errors.New("connection lost"))
				default:
					mock.ExpectRollback()
				}
			}
			body := `{"libraryId":3,"by":"name","direction":"asc","nodeIds":[5,1]}`
			query := ""
			switch tc.name {
			case "dry-run":
				query = "?dryRun=true"
				body = `{"libraryId":3,"by":"name","direction":"asc"}`
			case "stale":
				body = strings.Replace(body, "[5,1]", "[1,5]", 1)
			}
			rec := sendChildSort(h, body, query)
			if rec.Code != tc.status || !auth.checked {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
			if (rec.Header().Get(dryRunHeaderKey) == "true") != (tc.name == "dry-run") {
				t.Fatal(rec.Header())
			}
			if tc.status == 200 {
				var got struct {
					Code string         `json:"code"`
					Data map[string]int `json:"data"`
				}
				want := map[string]int{"libraryId": 3, "parentId": 9, "sortedCount": 2, "changedCount": 2}
				if json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Code != SuccessCode || !maps.Equal(got.Data, want) {
					t.Fatal(rec.Body)
				}
				if auth.event.Action != "node.children.sort" || auth.event.Metadata["mode"] != tc.name || auth.event.Metadata["dry_run"] != (tc.name == "dry-run") {
					t.Fatal(auth.event)
				}
			} else if auth.event.Success {
				t.Fatal("unexpected success audit")
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
