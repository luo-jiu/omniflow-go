package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	domainlibrary "omniflow-go/internal/domain/library"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/transport/http/middleware"
	"omniflow-go/internal/usecase"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type recycleAccess struct {
	principal actor.Actor
	policy    domainlibrary.AccessLockPolicy
}

func (a recycleAccess) AuthenticateActor(context.Context, string, string) (actor.Actor, error) {
	return a.principal, nil
}
func (a recycleAccess) LibraryOwnerID(context.Context, uint64) (uint64, error) {
	return a.policy.OwnerID, nil
}
func (a recycleAccess) LibraryAccessPolicy(_ context.Context, id uint64) (domainlibrary.AccessLockPolicy, error) {
	if id != 7 {
		return domainlibrary.AccessLockPolicy{}, errors.New("unexpected library")
	}
	return a.policy, nil
}

func TestRecycleBinReadAccess(t *testing.T) {
	for _, tc := range []struct {
		name   string
		user   string
		locked bool
		status int
		code   string
		reads  int
	}{
		{"owner", "5", false, 200, SuccessCode, 1},
		{"other owner", "6", false, 403, PermissionDenied, 0},
		{"locked", "5", true, 423, "LIBRARY_LOCKED", 0},
		{"unlocked", "5", true, 200, SuccessCode, 1},
		{"no session", "", false, 401, UnauthorizedCode, 0},
		{"missing actor", "", false, 403, PermissionDenied, 0},
		{"repository failure", "5", false, 500, ServiceErrorCode, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{DisableAutomaticPing: true, Logger: logger.Discard})
			if err != nil {
				t.Fatal(err)
			}
			reads := 0
			if err := gdb.Callback().Query().Before("gorm:query").Register("count_reads", func(*gorm.DB) { reads++ }); err != nil {
				t.Fatal(err)
			}
			if tc.reads != 0 {
				q := mock.ExpectQuery("SELECT .*library_id = .* AND deleted_at IS NOT NULL").WithArgs(int64(7))
				if tc.status == 500 {
					q.WillReturnError(errors.New("synthetic read failure"))
				} else {
					q.WillReturnRows(sqlmock.NewRows([]string{"id", "library_id", "name"}).AddRow(12, 7, "sample"))
				}
			}
			access := recycleAccess{principal: actor.Actor{Kind: actor.KindUser, ID: tc.user}, policy: domainlibrary.AccessLockPolicy{OwnerID: 5, Version: 2}}
			if tc.locked {
				access.policy.PublicKey = []byte{1}
			}
			grants := authz.NewLibraryUnlocks()
			authorizer := authz.NewLibraryAuthorizerWithAccessLocks(access, grants)
			h := NewNodeHandler(usecase.NewNodeUseCase(repository.NewNodeRepository(gdb), nil, authorizer, nil))
			router := gin.New()
			if tc.name != "missing actor" {
				router.Use(middleware.Auth(middleware.AuthOptions{Authenticator: access}))
			}
			router.GET("/api/v1/nodes/recycle/library/:libraryId", h.GetRecycleBinItems)
			req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/recycle/library/7", nil)
			if tc.user != "" {
				req.Header.Set("username", "synthetic")
				req.Header.Set("Authorization", "Bearer synthetic")
			}
			if tc.name == "unlocked" {
				proof, _, err := grants.IssueCLISessionGrant(authz.LibraryUnlockScope{OwnerID: 5, LibraryID: 7, Version: 2})
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set(authz.LibraryUnlockHeader, proof)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			var result struct {
				Code string
				Data []struct{ ID uint64 }
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if rec.Code != tc.status || result.Code != tc.code || reads != tc.reads {
				t.Fatalf("status=%d code=%s reads=%d, want %d %s %d", rec.Code, result.Code, reads, tc.status, tc.code, tc.reads)
			}
			if tc.status == 200 && (len(result.Data) != 1 || result.Data[0].ID != 12) {
				t.Fatal("unexpected items")
			}
			if tc.status != 200 && len(result.Data) > 0 {
				t.Fatal("items returned on error")
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
