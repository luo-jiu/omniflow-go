package usecase

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	_ "golang.org/x/image/webp"
	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/storage"
)

const recoverySizeLimit = 8 << 20

var ErrRecoveryUnavailable = errors.New("storage temporarily unavailable")

type RecoveredFile struct {
	ObjectID               int64
	Bytes                  []byte
	ContentType, Extension string
}

func (u *DirectoryUseCase) authorizeOrphanOwner(ctx context.Context, principal actor.Actor, libraryID uint64, write bool) (int64, error) {
	if principal.Kind != actor.KindUser || u == nil || u.authorizer == nil {
		return 0, authz.ErrPermissionDenied
	}
	// 未关联对象只能由资料库所有者访问。
	principal.Scopes = nil
	checker, ok := u.authorizer.(interface {
		AuthorizeLibraryContent(context.Context, actor.Actor, uint64) (int64, error)
	})
	if !ok {
		return 0, authz.ErrPermissionDenied
	}
	if write {
		resource := authz.Resource{Kind: "library", ID: fmt.Sprint(libraryID)}
		if err := u.authorizer.Authorize(ctx, principal, resource, authz.ActionWrite); err != nil {
			return 0, err
		}
	}
	return checker.AuthorizeLibraryContent(ctx, principal, libraryID)
}

// RecoverStorageOrphan returns one unlinked catalog object to its unlocked library owner.
func (u *DirectoryUseCase) RecoverStorageOrphan(ctx context.Context, principal actor.Actor, libraryID uint64, provider string, imageOnly bool) (RecoveredFile, error) {
	var empty RecoveredFile
	version, err := u.authorizeOrphanOwner(ctx, principal, libraryID, false)
	if err != nil {
		return empty, err
	}
	if u.nodes == nil || u.nodes.nodes == nil || u.registry == nil {
		return empty, ErrRecoveryUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	lookup := u.nodes.nodes.FindStorageOrphans
	candidates, err := lookup(ctx, libraryID, provider, recoverySizeLimit, imageOnly, 0)
	if err != nil {
		return empty, ErrRecoveryUnavailable
	}
	resultErr := ErrNotFound
	for _, object := range candidates {
		if ctx.Err() != nil {
			return empty, ErrRecoveryUnavailable
		}
		if !recoveryKeyInScope(object.ObjectKey, libraryID) {
			continue
		}
		store, err := u.registry.Get(object.Provider)
		if err != nil {
			resultErr = ErrRecoveryUnavailable
			continue
		}
		reader, ok := store.(storage.RecoveryReader)
		if !ok {
			resultErr = ErrRecoveryUnavailable
			continue
		}
		file, err := readRecoveryFile(ctx, reader, object, imageOnly)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			resultErr = ErrRecoveryUnavailable
			continue
		}
		current, err := lookup(ctx, libraryID, provider, recoverySizeLimit, false, object.ID)
		if err != nil {
			return empty, ErrRecoveryUnavailable
		}
		if len(current) != 1 || current[0] != object {
			continue
		}
		now, err := u.authorizeOrphanOwner(ctx, principal, libraryID, false)
		if err != nil {
			return empty, err
		}
		if now != version {
			return empty, authz.ErrLibraryLocked
		}
		return file, nil
	}
	return empty, resultErr
}

func recoveryKeyInScope(key string, libraryID uint64) bool {
	if key == "" || key == "." || key == ".." || path.Clean(key) != key || strings.HasPrefix(key, "/") || strings.Contains(key, "\\") {
		return false
	}
	// Older single-component object names rely on their catalog library ID.
	return !strings.Contains(key, "/") || strings.HasPrefix(key, fmt.Sprintf("libraries/%d/", libraryID))
}

func readRecoveryFile(ctx context.Context, store storage.RecoveryReader, ref storage.RecoveryObject, imageOnly bool) (RecoveredFile, error) {
	var empty RecoveredFile
	if ref.ContentLength <= 0 || ref.ContentLength > recoverySizeLimit {
		return empty, fs.ErrNotExist
	}
	body, err := store.OpenRecoveryObject(ctx, ref)
	if err != nil {
		return empty, err
	}
	defer body.Close()
	reader := bufio.NewReader(io.LimitReader(body, ref.ContentLength+1))
	mimeType, ext := "application/octet-stream", "bin"
	if imageOnly {
		prefix, err := reader.Peek(512)
		if err != nil && err != io.EOF {
			return empty, err
		}
		mimeType = http.DetectContentType(prefix)
		switch mimeType {
		case "image/jpeg":
			ext = "jpg"
		case "image/png":
			ext = "png"
		case "image/gif":
			ext = "gif"
		case "image/webp":
			ext = "webp"
		default:
			return empty, fs.ErrNotExist
		}
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return empty, err
	}
	if int64(len(data)) != ref.ContentLength {
		return empty, fs.ErrNotExist
	}
	if ref.ChecksumSha256 != "" {
		sum := sha256.Sum256(data)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), strings.TrimSpace(ref.ChecksumSha256)) {
			return empty, fs.ErrNotExist
		}
	}
	if imageOnly {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
			return empty, fs.ErrNotExist
		}
	}
	return RecoveredFile{ObjectID: ref.ID, Bytes: data, ContentType: mimeType, Extension: ext}, nil
}
