package usecase

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/storage"
)

type directoryContentTestAuthorizer struct {
	authz.AllowAll
	version atomic.Int64
}

func (a *directoryContentTestAuthorizer) AuthorizeLibraryContent(context.Context, actor.Actor, uint64) (int64, error) {
	return a.version.Load(), nil
}

type directoryContentTestStore struct {
	storage.ObjectStorage
}

type directoryContentTestObject struct{ *bytes.Reader }

func (directoryContentTestObject) Close() error { return nil }

func (directoryContentTestStore) GetObject(context.Context, string) (io.ReadCloser, storage.ObjectInfo, error) {
	return directoryContentTestObject{bytes.NewReader([]byte("synthetic media"))}, storage.ObjectInfo{}, nil
}

func TestDirectoryContentTokenOpaqueAndAuthorityBound(t *testing.T) {
	policy := &directoryContentTestAuthorizer{}
	useCase := &DirectoryUseCase{authorizer: policy}
	claim := directoryContentClaim{
		Actor: actor.Actor{ID: "synthetic-owner", Kind: actor.KindUser}, Proof: "synthetic-private-proof",
		LibraryID: 42, NodeID: 101, ExpiresAt: time.Now().Add(time.Minute),
		ObjectIdentity: directoryObjectIdentity("synthetic", "libraries/42/media.mp4"),
	}
	token, err := sealDirectoryContent(claim)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || bytes.Contains(sealed, []byte(claim.Proof)) || bytes.Contains(sealed, []byte(claim.Actor.ID)) {
		t.Fatalf("token did not protect private claims")
	}
	body, err := parseDirectoryContent(token)
	if err != nil || body.LibraryID != claim.LibraryID || body.NodeID != claim.NodeID || body.Proof != claim.Proof {
		t.Fatalf("token did not round-trip: %v", err)
	}
	if err := useCase.checkDirectoryContent(t.Context(), body); err != nil {
		t.Fatal(err)
	}
	policy.version.Add(1)
	if err := useCase.checkDirectoryContent(t.Context(), body); !errors.Is(err, authz.ErrLibraryLocked) {
		t.Fatalf("changed policy version accepted the old token: %v", err)
	}
	body.ExpiresAt = time.Now().Add(-time.Second)
	if err := useCase.checkDirectoryContent(t.Context(), body); !errors.Is(err, ErrExpired) {
		t.Fatalf("expired token accepted: %v", err)
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := parseDirectoryContent(base64.RawURLEncoding.EncodeToString(sealed)); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("altered token accepted: %v", err)
	}
	if _, err := parseDirectoryContent(strings.Repeat("a", directoryContentMaxToken+1)); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("oversize token accepted: %v", err)
	}
}

func TestDirectoryContentStopsAnActiveStreamOnPolicyChange(t *testing.T) {
	policy := &directoryContentTestAuthorizer{}
	useCase := &DirectoryUseCase{authorizer: policy}
	claim := directoryContentClaim{
		Actor: actor.Actor{ID: "42", Kind: actor.KindUser}, LibraryID: 42, ExpiresAt: time.Now().Add(time.Minute),
	}
	content, err := useCase.openDirectoryContentStream(t.Context(), claim, directoryContentTestStore{}, "synthetic.mp4")
	if err != nil {
		t.Fatal(err)
	}
	defer content.Close()
	if n, err := content.Reader.Read(make([]byte, 2)); err != nil || n != 2 {
		t.Fatalf("read before locking: %d, %v", n, err)
	}
	policy.version.Add(1)
	select {
	case <-content.Context.Done():
	case <-time.After(3 * directoryAccessInterval):
		t.Fatal("stream continued after relock")
	}
}
