package usecase

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"omniflow-go/internal/storage"
)

type legacyFileKeyTestStore struct {
	storage.ObjectStorage
	uploaded []string
	signed   []string
}

func (*legacyFileKeyTestStore) Bucket() string { return "synthetic" }

func (s *legacyFileKeyTestStore) Upload(_ context.Context, key string, _ io.Reader, _ int64, _ string) error {
	s.uploaded = append(s.uploaded, key)
	return nil
}

func (s *legacyFileKeyTestStore) GetPresignedURL(_ context.Context, key string, _ time.Duration) (string, error) {
	s.signed = append(s.signed, key)
	return "http://example.test/" + key, nil
}

type legacyFileKeyLookup map[string]bool

func (lookup legacyFileKeyLookup) HasLibraryObjectKey(_ context.Context, bucket, key string) (bool, error) {
	return lookup[bucket+"/"+key], nil
}

func TestLegacyFileRoutesRejectReservedAndRegisteredObjectKeys(t *testing.T) {
	store := &legacyFileKeyTestStore{}
	useCase := &FileUseCase{store: store, libraryKeys: legacyFileKeyLookup{"synthetic/imported/photo.png": true}}
	for _, path := range []string{"libraries/42", "imported"} {
		_, err := useCase.GetFileLink(t.Context(), GetObjectLinkQuery{Path: path, FileName: "photo.png"})
		if !errors.Is(err, ErrForbidden) {
			t.Fatalf("legacy read of %q not denied: %v", path, err)
		}
		_, err = useCase.UploadAndGetLink(t.Context(), UploadObjectCommand{Path: path, FileName: "photo.png", Content: strings.NewReader("")})
		if !errors.Is(err, ErrForbidden) {
			t.Fatalf("legacy write of %q not denied: %v", path, err)
		}
	}
	if _, err := useCase.GetFileLink(t.Context(), GetObjectLinkQuery{Path: "public/../libraries/42", FileName: "photo.png"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("non-canonical key accepted: %v", err)
	}
	if len(store.uploaded) != 0 || len(store.signed) != 0 {
		t.Fatal("denied objects reached the store")
	}
	if _, err := useCase.UploadAndGetLink(t.Context(), UploadObjectCommand{Path: "public", FileName: "photo.png", Content: strings.NewReader("")}); err != nil {
		t.Fatal(err)
	}
	if len(store.uploaded) != 1 || store.uploaded[0] != "public/photo.png" || len(store.signed) != 1 {
		t.Fatal("legacy public key did not succeed")
	}
}
