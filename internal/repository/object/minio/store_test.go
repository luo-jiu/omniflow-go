package repository

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"omniflow-go/internal/config"

	"github.com/minio/minio-go/v7"
)

func TestNormalizeMinIOEndpoint(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		raw       string
		useSSL    bool
		wantHost  string
		wantSSL   bool
		wantError bool
	}{
		{
			name:     "plain host port",
			raw:      "localhost:9000",
			useSSL:   false,
			wantHost: "localhost:9000",
			wantSSL:  false,
		},
		{
			name:     "http url",
			raw:      "http://localhost:9000",
			useSSL:   true,
			wantHost: "localhost:9000",
			wantSSL:  false,
		},
		{
			name:     "https url",
			raw:      "https://storage.example.com:9000",
			useSSL:   false,
			wantHost: "storage.example.com:9000",
			wantSSL:  true,
		},
		{
			name:      "empty endpoint",
			raw:       " ",
			useSSL:    false,
			wantError: true,
		},
		{
			name:      "invalid endpoint url",
			raw:       "http://%",
			useSSL:    false,
			wantError: true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			gotHost, gotSSL, err := normalizeMinIOEndpoint(tc.raw, tc.useSSL)
			if tc.wantError {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotHost != tc.wantHost {
				t.Fatalf("host mismatch: got %q, want %q", gotHost, tc.wantHost)
			}
			if gotSSL != tc.wantSSL {
				t.Fatalf("ssl mismatch: got %v, want %v", gotSSL, tc.wantSSL)
			}
		})
	}
}

func TestNewStoreFromConfigUsesPublicEndpointForPresignedURL(t *testing.T) {
	t.Parallel()

	store, cleanup, err := NewStoreFromConfig("local-minio", config.ProviderConfig{
		Type:           "minio",
		Endpoint:       "host.docker.internal:9000",
		PublicEndpoint: "http://localhost:9000",
		AccessKey:      "admin",
		SecretKey:      "admin123",
		Bucket:         "my-bucket",
		UseSSL:         false,
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	defer cleanup()

	rawURL, err := store.GetPresignedURL(context.Background(), "user/1/avatar.webp", time.Minute)
	if err != nil {
		t.Fatalf("get presigned url: %v", err)
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse presigned url: %v", err)
	}
	if parsed.Scheme != "http" {
		t.Fatalf("scheme mismatch: got %q, want http", parsed.Scheme)
	}
	if parsed.Host != "localhost:9000" {
		t.Fatalf("host mismatch: got %q, want localhost:9000", parsed.Host)
	}
}

func TestIsBucketAlreadyExistsError(t *testing.T) {
	t.Parallel()

	if !isBucketAlreadyExistsError(minio.ErrorResponse{Code: "BucketAlreadyOwnedByYou"}) {
		t.Fatalf("expected BucketAlreadyOwnedByYou to be treated as already-exists")
	}
	if !isBucketAlreadyExistsError(minio.ErrorResponse{Code: "BucketAlreadyExists"}) {
		t.Fatalf("expected BucketAlreadyExists to be treated as already-exists")
	}
	if isBucketAlreadyExistsError(minio.ErrorResponse{Code: "AccessDenied"}) {
		t.Fatalf("did not expect AccessDenied to be treated as already-exists")
	}
	if isBucketAlreadyExistsError(errors.New("network error")) {
		t.Fatalf("did not expect generic error to be treated as already-exists")
	}
}

func TestUploadObjectMissingDoesNotMaskStorageFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/test/missing" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	store, cleanup, err := NewStoreFromConfig("fake", config.ProviderConfig{Endpoint: server.URL, Bucket: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ctx := context.Background()
	if _, err := store.StatObject(ctx, "missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing key: %v", err)
	}
	if _, err := store.StatObject(ctx, "other"); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("denied HEAD: %v", err)
	}
	if err := store.AbortMultipartUpload(ctx, "missing", "id"); err != nil {
		t.Fatalf("repeated abort: %v", err)
	}
	if err := store.AbortMultipartUpload(ctx, "other", "id"); err == nil {
		t.Fatalf("denied abort should remain retryable")
	}
}
