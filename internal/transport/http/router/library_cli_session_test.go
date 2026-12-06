package router

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/transport/http/handler"
	"omniflow-go/internal/transport/http/middleware"
	"omniflow-go/internal/usecase"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type cliSessionTestLogin string

func (login cliSessionTestLogin) AuthenticateActor(_ context.Context, username, token string) (actor.Actor, error) {
	if username != "fixture-cli" || token != string(login) {
		return actor.Actor{}, authz.ErrPermissionDenied
	}
	return actor.Actor{Kind: actor.KindUser, ID: "42", Name: username}, nil
}

func cliSessionRouterFixture(t *testing.T) (*gin.Engine, sqlmock.Sqlmock, cliSessionTestLogin) {
	t.Helper()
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
	repo := repository.NewLibraryRepository(gdb)
	grants := authz.NewLibraryUnlocks()
	authorizer := authz.NewLibraryAuthorizerWithAccessLocks(repo, grants)
	uc := usecase.NewLibraryUseCaseWithAccessLocks(repo, nil, authorizer, nil, grants)
	router := gin.New()
	login := cliSessionTestLogin(uuid.NewString())
	router.Use(middleware.Auth(middleware.AuthOptions{Authenticator: login}))
	registerLibraryRoutes(router.Group("/api/v1"), handler.NewLibraryHandler(uc))
	return router, mock, login
}

func expectCLITestPolicy(mock sqlmock.Sqlmock, pub []byte) {
	mock.ExpectQuery(`SELECT .*"user_id".* FROM "libraries" .*`).WithArgs(int64(73), 1).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "access_lock_public_key", "access_lock_version"}).
			AddRow(int64(42), pub, 4))
}

func TestCLISessionHTTPAuthorization(t *testing.T) {
	engine, mock, login := cliSessionRouterFixture(t)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	publicKey, err := key.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path string, body any, proof string, status int) json.RawMessage {
		t.Helper()
		expectCLITestPolicy(mock, publicKey)
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/api/v1/libraries/73"+path, bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("username", "fixture-cli")
		req.Header.Set("Authorization", "Bearer "+string(login))
		req.Header.Set(authz.LibraryUnlockHeader, proof)
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s returned %d, want %d", method, path, response.Code, status)
		}
		var envelope struct{ Data json.RawMessage }
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Data
	}

	request(http.MethodGet, "/tree-revision", nil, "", http.StatusLocked)
	var challenge struct {
		ChallengeID string
		Challenge   []byte
	}
	data := request(http.MethodPost, "/access-lock/challenge", map[string]string{"action": "cli-session"}, "", http.StatusOK)
	if err := json.Unmarshal(data, &challenge); err != nil || challenge.ChallengeID == "" || len(challenge.Challenge) != 32 {
		t.Fatalf("invalid challenge: %v", err)
	}
	hash := sha256.Sum256(challenge.Challenge)
	sig, err := ecdsa.SignASN1(rand.Reader, key, hash[:])
	if err != nil {
		t.Fatal(err)
	}
	verify := map[string]any{"challengeId": challenge.ChallengeID, "signature": sig}
	data = request(http.MethodPost, "/access-lock/verify?dryRun=true", verify, "", http.StatusOK)
	var preview struct {
		DryRun bool
		Result usecase.LibraryAccessResult
	}
	if err := json.Unmarshal(data, &preview); err != nil || !preview.DryRun || !preview.Result.AccessLocked || preview.Result.UnlockToken != "" {
		t.Fatalf("invalid dry-run response: %v", err)
	}
	data = request(http.MethodPost, "/access-lock/verify", verify, "", http.StatusOK)
	var issued usecase.LibraryAccessResult
	if err := json.Unmarshal(data, &issued); err != nil || issued.UnlockToken == "" || !issued.AccessLocked || issued.ExpiresAt == nil {
		t.Fatalf("invalid grant response: %v", err)
	}
	mock.MatchExpectationsInOrder(false)
	mock.ExpectQuery(`SELECT .* FROM "library_tree_revisions" WHERE .*`).WithArgs(int64(73)).
		WillReturnRows(sqlmock.NewRows([]string{"tree_revision", "label_revision"}).AddRow(31, 17))
	request(http.MethodGet, "/tree-revision", nil, issued.UnlockToken, http.StatusOK)
	request(http.MethodPost, "/access-lock/renew", nil, issued.UnlockToken, http.StatusLocked)
	request(http.MethodDelete, "/access-lock/unlock", nil, issued.UnlockToken, http.StatusOK)
	request(http.MethodGet, "/tree-revision", nil, issued.UnlockToken, http.StatusLocked)
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
