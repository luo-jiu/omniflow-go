package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/config"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/storage"
	"omniflow-go/internal/transport/http/middleware"
	"omniflow-go/internal/usecase"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type thumbnailTestAuthorizer struct{}

func (thumbnailTestAuthorizer) Authorize(
	_ context.Context, principal actor.Actor, resource authz.Resource, action authz.Action,
) error {
	if principal.ID == "owner" && resource.Kind == "library" && resource.ID == "3" && action == authz.ActionRead {
		return nil
	}
	return authz.ErrPermissionDenied
}

type thumbnailTestStore struct {
	storage.ObjectStorage
	got []string
}

func (s *thumbnailTestStore) GetObject(_ context.Context, key string) (io.ReadCloser, storage.ObjectInfo, error) {
	s.got = append(s.got, key)
	switch key {
	case "offline":
		return nil, storage.ObjectInfo{}, errors.New("storage offline")
	case "non-image":
		return io.NopCloser(strings.NewReader("not an image")), storage.ObjectInfo{}, nil
	}
	fill := color.RGBA{R: 255, A: 255}
	if key == "version-two" {
		fill = color.RGBA{B: 255, A: 255}
	}
	content := image.NewRGBA(image.Rect(0, 0, 640, 320))
	for y := range 320 {
		for x := range 640 {
			content.SetRGBA(x, y, fill)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, content); err != nil {
		return nil, storage.ObjectInfo{}, err
	}
	return io.NopCloser(&buf), storage.ObjectInfo{Size: int64(buf.Len())}, nil
}

func TestFileThumbnailVersionAndPermissions(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{
		DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	store := &thumbnailTestStore{}
	registry := storage.NewStorageRegistry()
	_, err = registry.Reload(&config.StorageConfig{
		DefaultProvider: "test", Providers: map[string]config.ProviderConfig{
			"test": {Type: "MINIO", Endpoint: "localhost:9000", Bucket: "test"},
		},
	}, func(string, config.ProviderConfig) (storage.ObjectStorage, func(), error) { return store, nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	authorizer := thumbnailTestAuthorizer{}
	nodes := usecase.NewNodeUseCase(repository.NewNodeRepository(db), nil, authorizer, nil)
	handler := NewDirectoryHandler(usecase.NewDirectoryUseCase(nodes, registry, authorizer, nil))
	router := gin.New()
	router.Use(middleware.Auth(middleware.AuthOptions{}))
	router.GET("/api/v1/nodes/:nodeId/library/:libraryId/thumbnail", handler.GetFileThumbnail)

	const coverQuery = "?variant=cover"
	request := func(name, query string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/9/library/3/thumbnail"+query, nil)
		if name != "" {
			req.Header.Set("Authorization", "Bearer test-token")
			req.Header.Set("username", name)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		return response
	}
	assertError := func(name, query string, status int, code string) {
		t.Helper()
		response := request(name, query)
		var result Result
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != status || result.Code != code {
			t.Fatalf("error response %d: %s (%v)", response.Code, response.Body, err)
		}
		if response.Header().Get("X-Thumbnail-Variant") != "" {
			t.Fatalf("error response claims a thumbnail variant: %v", response.Header())
		}
	}
	expectNode := func(storageKey string, fileSize int64) {
		for range 2 {
			mock.ExpectQuery(`SELECT .* FROM "nodes"`).WillReturnRows(
				sqlmock.NewRows([]string{"id", "library_id", "node_type", "name"}).AddRow(9, 3, 1, "test"),
			)
		}
		mock.ExpectQuery(`SELECT .* FROM "node_files"`).WillReturnRows(
			sqlmock.NewRows([]string{"file_id", "storage_object_id", "file_size"}).AddRow(9, 22, fileSize),
		)
		mock.ExpectQuery(`SELECT .* FROM "storage_objects"`).WillReturnRows(
			sqlmock.NewRows([]string{"id", "object_key", "provider", "bucket"}).AddRow(22, storageKey, "test", "test"),
		)
	}
	for _, test := range []struct {
		version, query string
		width          int
	}{
		{"version-one", "", 320},
		{"version-one", coverQuery, 640},
		{"version-one", "?variant=grid", 320},
		{"version-one", coverQuery, 640},
		{"version-one", "?variant=", 320},
		{"version-two", "", 320},
	} {
		expectNode(test.version, 1024)
		response := request("owner", test.query)
		if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("unexpected response %d, headers %v", response.Code, response.Header())
		}
		wantVariant := ""
		if test.query == coverQuery {
			wantVariant = "cover"
		}
		if variant := response.Header().Get("X-Thumbnail-Variant"); variant != wantVariant {
			t.Fatalf("thumbnail variant = %q, want %q", variant, wantVariant)
		}
		content, format, err := image.Decode(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if size := content.Bounds().Size(); size != image.Pt(test.width, 320) {
			t.Fatalf("thumbnail %q size = %v, want %v", test.query, size, image.Pt(test.width, 320))
		}
		if response.Header().Get("Content-Type") != "image/"+format {
			t.Fatalf("response claims %s for %s", response.Header().Get("Content-Type"), format)
		}
		red, _, blue, _ := content.At(160, 160).RGBA()
		if red == blue || (test.version == "version-one") != (red > blue) {
			t.Fatalf("response content does not match %s", test.version)
		}
	}
	assertError("", coverQuery, http.StatusUnauthorized, UnauthorizedCode)
	assertError("another-user", coverQuery, http.StatusForbidden, PermissionDenied)
	assertError("owner", "?variant=Cover", http.StatusBadRequest, ClientErrorCode)
	mock.ExpectQuery(`SELECT .* FROM "nodes"`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	assertError("owner", "", http.StatusNotFound, ClientErrorCode)
	expectNode("too-large", 33<<20)
	assertError("owner", coverQuery, http.StatusRequestEntityTooLarge, ClientErrorCode)
	expectNode("non-image", 1024)
	assertError("owner", coverQuery, http.StatusUnsupportedMediaType, ClientErrorCode)
	expectNode("offline", 1024)
	assertError("owner", "", http.StatusServiceUnavailable, ServiceErrorCode)
	if got := strings.Join(store.got, ","); got != "version-one,version-one,version-two,non-image,offline" {
		t.Fatalf("unexpected source reads: %v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
