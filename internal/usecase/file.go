package usecase

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path"
	"path/filepath"
	"strings"
	"time"

	"omniflow-go/internal/repository"
	"omniflow-go/internal/storage"
)

type UploadObjectCommand struct {
	Path        string
	FileName    string
	FileSize    int64
	ContentType string
	Content     io.Reader
}

type GetObjectLinkQuery struct {
	Path          string
	FileName      string
	ExpiryMinutes int
}

type FileUseCase struct {
	store       storage.ObjectStorage
	libraryKeys libraryObjectKeyLookup
}

type libraryObjectKeyLookup interface {
	HasLibraryObjectKey(ctx context.Context, bucket, objectKey string) (bool, error)
}

// NewFileUseCase 创建旧对象接口，保护资料库使用的现有对象键。
func NewFileUseCase(store storage.ObjectStorage, nodes *repository.NodeRepository) *FileUseCase {
	files := &FileUseCase{store: store}
	if nodes != nil {
		files.libraryKeys = nodes
	}
	return files
}

func (u *FileUseCase) UploadAndGetLink(ctx context.Context, cmd UploadObjectCommand) (string, error) {
	if err := u.ensureStoreConfigured(); err != nil {
		return "", err
	}
	if cmd.Content == nil {
		slog.WarnContext(ctx, "file.upload.invalid_argument", "reason", "content_missing")
		return "", fmt.Errorf("%w: file content is required", ErrInvalidArgument)
	}
	if cmd.FileSize < 0 {
		slog.WarnContext(ctx, "file.upload.invalid_argument", "reason", "file_size_lt_zero", "file_size", cmd.FileSize)
		return "", fmt.Errorf("%w: file size must be >= 0", ErrInvalidArgument)
	}

	objectName, err := u.legacyObjectName(ctx, cmd.Path, cmd.FileName)
	if err != nil {
		return "", err
	}

	contentType := strings.TrimSpace(cmd.ContentType)
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	if err := u.store.Upload(ctx, objectName, cmd.Content, cmd.FileSize, contentType); err != nil {
		return "", err
	}
	url, err := u.store.GetPresignedURL(ctx, objectName, 60*time.Minute)
	if err != nil {
		return "", err
	}
	slog.InfoContext(ctx, "file.upload.completed",
		"object_name", objectName,
		"file_size", cmd.FileSize,
		"content_type", contentType,
	)
	return url, nil
}

func (u *FileUseCase) GetFileLink(ctx context.Context, query GetObjectLinkQuery) (string, error) {
	if err := u.ensureStoreConfigured(); err != nil {
		return "", err
	}

	objectName, err := u.legacyObjectName(ctx, query.Path, query.FileName)
	if err != nil {
		return "", err
	}

	expiry := query.ExpiryMinutes
	if expiry <= 0 {
		expiry = 60
	}
	url, err := u.store.GetPresignedURL(ctx, objectName, time.Duration(expiry)*time.Minute)
	if err != nil {
		return "", err
	}
	slog.DebugContext(ctx, "file.link.generated",
		"object_name", objectName,
		"expiry_minutes", expiry,
	)
	return url, nil
}

func buildObjectName(pathValue, fileName string) (string, error) {
	name := strings.TrimSpace(fileName)
	if name == "" {
		return "", fmt.Errorf("%w: file name is required", ErrInvalidArgument)
	}

	name = filepath.Base(name)
	pathValue = strings.Trim(strings.TrimSpace(pathValue), "/")
	if pathValue == "" {
		pathValue = "default"
	}
	return pathValue + "/" + name, nil
}

func (u *FileUseCase) legacyObjectName(ctx context.Context, pathValue, fileName string) (string, error) {
	objectName, err := buildObjectName(pathValue, fileName)
	if err != nil {
		return "", err
	}
	if path.Clean(objectName) != objectName || strings.ContainsAny(objectName, "\\\x00\r\n") {
		return "", fmt.Errorf("%w: invalid object path", ErrInvalidArgument)
	}
	root, _, _ := strings.Cut(objectName, "/")
	if strings.EqualFold(root, "libraries") {
		return "", ErrForbidden
	}
	if u.libraryKeys == nil {
		return "", fmt.Errorf("library object lookup not configured")
	}
	registered, err := u.libraryKeys.HasLibraryObjectKey(ctx, u.store.Bucket(), objectName)
	if err != nil {
		return "", err
	}
	if registered {
		return "", ErrForbidden
	}
	return objectName, nil
}

func (u *FileUseCase) ensureStoreConfigured() error {
	if u == nil || u.store == nil {
		return fmt.Errorf("%w: object storage not configured", ErrInvalidArgument)
	}
	return nil
}
