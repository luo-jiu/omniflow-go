package handler

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"omniflow-go/internal/config"
	minioStore "omniflow-go/internal/repository/object/minio"
	"omniflow-go/internal/storage"
	"omniflow-go/internal/transport/http/middleware"
	"omniflow-go/internal/usecase"

	"github.com/gin-gonic/gin"
)

func TestDirectoryContentRangeAndHead(t *testing.T) {
	for _, test := range []struct {
		name, method, rangeValue, match, body, contentRange string
		status                                              int
	}{
		{"range", http.MethodGet, "bytes=2-4", `"rev1"`, "234", "bytes 2-4/10", http.StatusPartialContent},
		{"suffix", http.MethodGet, "bytes=-2", "", "89", "bytes 8-9/10", http.StatusPartialContent},
		{"head range", http.MethodHead, "bytes=2-4", "", "", "bytes 2-4/10", http.StatusPartialContent},
		{"full", http.MethodGet, "", "", "0123456789", "", http.StatusOK},
		{"mismatch", http.MethodGet, "bytes=2-4", `"old"`, "", "", http.StatusPreconditionFailed},
		{"unsatisfiable", http.MethodGet, "bytes=30-", "", "", "bytes */10", http.StatusRequestedRangeNotSatisfiable},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(test.method, middleware.DirectoryContentPath, nil)
			req.Header.Set("Range", test.rangeValue)
			req.Header.Set("If-Match", test.match)
			response := httptest.NewRecorder()
			content := usecase.DirectoryContent{
				Info:    storage.ObjectInfo{Size: 10, ContentType: "video/mp4", ETag: "rev1"},
				Context: req.Context(),
			}
			if test.method != http.MethodHead {
				content.Reader = bytes.NewReader([]byte("0123456789"))
			}
			serveDirectoryContent(response, req, content)
			if response.Code != test.status || response.Header().Get("Content-Range") != test.contentRange {
				t.Fatalf("response: got %d %q, want %d %q", response.Code, response.Header().Get("Content-Range"), test.status, test.contentRange)
			}
			if test.status != http.StatusRequestedRangeNotSatisfiable && response.Body.String() != test.body {
				t.Fatalf("response length/content mismatch: %q", response.Body.String())
			}
			if response.Header().Get("Cache-Control") != "private, no-store" {
				t.Fatal("directory content must not be cached")
			}
		})
	}
}

func TestDirectoryContentSeeksMinIOReaderThroughRange(t *testing.T) {
	const key = "libraries/42/synthetic.mp4"
	const sample = "0123456789"
	requests := make(chan string, 4)
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/fixture/"+key {
			http.NotFound(w, req)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("ETag", `"synthetic"`)
		w.Header().Set("Last-Modified", "Sun, 29 Nov 2026 00:00:00 GMT")
		if req.Method == http.MethodHead {
			w.Header().Set("Content-Length", fmt.Sprint(len(sample)))
			return
		}
		select {
		case requests <- req.Header.Get("Range"):
		default:
		}
		if req.Header.Get("Range") != "bytes=3-" {
			http.Error(w, "unexpected range", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Length", "7")
		w.Header().Set("Content-Range", "bytes 3-9/10")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, sample[3:])
	}))
	defer s3.Close()
	store, cleanup, err := minioStore.NewStoreFromConfig("fixture", config.ProviderConfig{
		Endpoint: strings.TrimPrefix(s3.URL, "http://"), AccessKey: "testkey", SecretKey: "testsecret", Bucket: "fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	reader, info, err := store.GetObject(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	request := httptest.NewRequest(http.MethodGet, middleware.DirectoryContentPath, nil)
	request.Header.Set("Range", "bytes=3-5")
	response := httptest.NewRecorder()
	serveDirectoryContent(response, request, usecase.DirectoryContent{
		Info: info, Reader: reader.(io.ReadSeeker), Context: t.Context(),
	})
	if response.Code != http.StatusPartialContent || response.Header().Get("Content-Range") != "bytes 3-5/10" ||
		response.Body.String() != "345" || response.Header().Get("ETag") != `"synthetic"` {
		t.Fatalf("response: %d, %v, %q", response.Code, response.Header(), response.Body.String())
	}
	select {
	case got := <-requests:
		if got != "bytes=3-" {
			t.Fatalf("expected offset seek, got %q", got)
		}
	default:
		t.Fatal("object store did not receive a byte-range request")
	}
}

func TestRevokedDirectoryContentIsNotWritten(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	request := httptest.NewRequest(http.MethodGet, middleware.DirectoryContentPath, nil)
	response := httptest.NewRecorder()
	serveDirectoryContent(response, request, usecase.DirectoryContent{
		Info:    storage.ObjectInfo{Size: 1},
		Reader:  bytes.NewReader([]byte("X")),
		Context: ctx,
	})
	if response.Body.Len() != 0 {
		t.Fatal("revoked stream wrote media bytes")
	}
}

func TestDirectoryContentTransportsWithCORSAndRedactedTicket(t *testing.T) {
	router := gin.New()
	router.Use(middleware.ExtractDirectoryContentToken())
	h := NewDirectoryHandler(usecase.NewDirectoryUseCase(nil, nil, nil, nil))
	router.OPTIONS(middleware.DirectoryContentPath, h.ServeDirectoryContent)
	router.GET(middleware.DirectoryContentPath, func(ctx *gin.Context) {
		if ctx.Request.URL.RawQuery != "" || ctx.Request.RequestURI != middleware.DirectoryContentPath ||
			middleware.DirectoryContentToken(ctx) != "test-ticket" {
			t.Error("upstream route did not redact and extract the query ticket")
		}
		h.ServeDirectoryContent(ctx)
	})
	preflight := httptest.NewRecorder()
	router.ServeHTTP(preflight, httptest.NewRequest(http.MethodOptions, middleware.DirectoryContentPath, nil))
	if preflight.Code != http.StatusNoContent || preflight.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("preflight: %d %v", preflight.Code, preflight.Header())
	}
	denied := httptest.NewRecorder()
	router.ServeHTTP(denied, httptest.NewRequest(http.MethodGet, middleware.DirectoryContentPath+"?token=test-ticket", nil))
	if denied.Code != http.StatusUnauthorized || denied.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("bad ticket: %d %v", denied.Code, denied.Header())
	}
	request := httptest.NewRequest(http.MethodGet, "https://fixture.test/api/v1/directory/link", nil)
	if got := directoryContentURL(request, "other-ticket"); got != "https://fixture.test/api/v1/directory/content?token=other-ticket" {
		t.Fatalf("unexpected generated URL %q", got)
	}
}
