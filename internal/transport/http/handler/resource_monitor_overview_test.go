package handler

import (
	"net/http/httptest"
	"strings"
	"testing"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/transport/http/middleware"
	"omniflow-go/internal/usecase"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestLibraryOverviewHTTPBindsOnlyPositiveScopesAndReturnsEmptyBuckets(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewResourceMonitorHandler(usecase.NewResourceMonitorUseCaseWithAuthorizer(
		repository.NewResourceMonitorRepository(gdb), nil, nil, authz.NewAllowAll()))
	router := gin.New()
	router.Use(func(ctx *gin.Context) {
		ctx.Set(middleware.ActorKey, actor.Actor{ID: "81", Kind: actor.KindUser})
		ctx.Next()
	})
	router.GET("/libraries/:libraryId/overview", handler.LibraryOverview)
	for _, id := range []string{"0", "bad", "-3"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/libraries/"+id+"/overview", nil))
		if w.Code != 400 {
			t.Fatal(id, w.Code, w.Body.String())
		}
	}
	mock.ExpectQuery("WITH scoped_objects").WithArgs(81, 4, 4).WillReturnRows(sqlmock.NewRows([]string{"physical_bytes"}))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/libraries/4/overview", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"buckets":[]`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
