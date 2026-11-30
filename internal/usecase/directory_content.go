package usecase

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/storage"
)

const (
	directoryContentMaxExpiry = 7 * 24 * time.Hour
	directoryContentMaxToken  = 4096
	directoryAccessInterval   = time.Second
)

type directoryContentClaim struct {
	Actor          actor.Actor
	Proof          string
	LibraryID      uint64
	NodeID         uint64
	Version        int64
	ExpiresAt      time.Time
	ObjectIdentity [sha256.Size]byte
}

// 凭证仅在签发它的服务进程内可用，进程重启时既有链接和解锁会话一并失效。
var directoryContentCipher = sync.OnceValues(func() (cipher.AEAD, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(secret[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
})

func directoryContentExpiry(lifetime time.Duration) time.Time {
	if lifetime <= 0 {
		lifetime = time.Hour
	}
	return time.Now().Add(min(lifetime, directoryContentMaxExpiry))
}

func directoryObjectIdentity(provider, key string) [sha256.Size]byte {
	return sha256.Sum256([]byte(provider + "\x00" + key))
}

func sealDirectoryContent(claim directoryContentClaim) (string, error) {
	codec, err := directoryContentCipher()
	if err != nil {
		return "", err
	}
	plain, err := json.Marshal(claim)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(codec.Seal(nil, nil, plain, nil)), nil
}

func parseDirectoryContent(token string) (directoryContentClaim, error) {
	var claim directoryContentClaim
	if len(token) == 0 || len(token) > directoryContentMaxToken {
		return claim, ErrUnauthorized
	}
	content, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil {
		return claim, ErrUnauthorized
	}
	codec, err := directoryContentCipher()
	if err != nil {
		return claim, err
	}
	decoded, err := codec.Open(nil, nil, content, nil)
	if err != nil || json.Unmarshal(decoded, &claim) != nil {
		return claim, ErrUnauthorized
	}
	return claim, nil
}

func (u *DirectoryUseCase) authorizeFileContent(ctx context.Context, principal actor.Actor, libraryID uint64) (int64, error) {
	if principal.IsZero() || principal.Kind == actor.KindAnonymous {
		return 0, ErrUnauthorized
	}
	if checker, ok := u.authorizer.(interface {
		AuthorizeLibraryContent(context.Context, actor.Actor, uint64) (int64, error)
	}); ok {
		return checker.AuthorizeLibraryContent(ctx, principal, libraryID)
	}
	return 0, u.authorize(ctx, principal, libraryID, authz.ActionRead)
}

func (u *DirectoryUseCase) checkDirectoryContent(ctx context.Context, claim directoryContentClaim) error {
	if !time.Now().Before(claim.ExpiresAt) {
		return ErrExpired
	}
	version, err := u.authorizeFileContent(ctx, claim.Actor, claim.LibraryID)
	if err != nil {
		return err
	}
	if version != claim.Version {
		return authz.ErrLibraryLocked
	}
	return nil
}

// DirectoryContent 是当前请求的可寻址正文。调用方负责调用 Close。
type DirectoryContent struct {
	Reader  io.ReadSeeker
	Info    storage.ObjectInfo
	Context context.Context
	Close   func()
}

// OpenDirectoryContent 验证临时凭证，持续守护已开始的读取。
func (u *DirectoryUseCase) OpenDirectoryContent(ctx context.Context, token string, headOnly bool) (DirectoryContent, error) {
	claim, err := parseDirectoryContent(token)
	if err != nil {
		return DirectoryContent{}, err
	}
	ctx = authz.WithLibraryUnlockProof(ctx, claim.Proof)
	if err = u.checkDirectoryContent(ctx, claim); err != nil {
		return DirectoryContent{}, err
	}
	if u.nodes == nil || u.registry == nil {
		return DirectoryContent{}, errNodeRepositoryNotConfigured
	}
	infos, err := u.nodes.listFileStorageInfo(ctx, claim.LibraryID, []uint64{claim.NodeID})
	if err != nil {
		return DirectoryContent{}, err
	}
	if len(infos) != 1 || directoryObjectIdentity(infos[0].ProviderAlias, infos[0].StorageKey) != claim.ObjectIdentity {
		return DirectoryContent{}, ErrNotFound
	}
	info := infos[0]
	store, err := u.registry.Get(info.ProviderAlias)
	if err != nil {
		return DirectoryContent{}, err
	}
	if headOnly {
		metadata, statErr := store.StatObject(ctx, info.StorageKey)
		return DirectoryContent{Info: metadata, Context: ctx, Close: func() {}}, statErr
	}

	return u.openDirectoryContentStream(ctx, claim, store, info.StorageKey)
}

func (u *DirectoryUseCase) openDirectoryContentStream(
	ctx context.Context, claim directoryContentClaim, store storage.ObjectStorage, storageKey string,
) (DirectoryContent, error) {
	streamCtx, cancel := context.WithDeadline(ctx, claim.ExpiresAt)
	go u.watchDirectoryContent(streamCtx, cancel, claim)

	reader, metadata, err := store.GetObject(streamCtx, storageKey)
	if err != nil {
		cancel()
		return DirectoryContent{}, err
	}
	seekable, ok := reader.(io.ReadSeeker)
	if !ok {
		cancel()
		_ = reader.Close()
		return DirectoryContent{}, fmt.Errorf("object storage reader does not support range requests")
	}
	return DirectoryContent{
		Reader: seekable, Info: metadata, Context: streamCtx,
		Close: func() {
			cancel()
			_ = reader.Close()
		},
	}, nil
}

func (u *DirectoryUseCase) watchDirectoryContent(
	ctx context.Context, cancel context.CancelFunc, claim directoryContentClaim,
) {
	timer := time.NewTicker(directoryAccessInterval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			check, stop := context.WithTimeout(ctx, directoryAccessInterval)
			err := u.checkDirectoryContent(check, claim)
			stop()
			if err != nil {
				cancel()
				return
			}
		}
	}
}
