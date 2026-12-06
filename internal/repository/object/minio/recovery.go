package repository

import (
	"context"
	"io"
	"io/fs"
	"strings"

	"github.com/minio/minio-go/v7"
	"omniflow-go/internal/storage"
)

// OpenRecoveryObject binds the read to the catalog locator and the ETag seen by HEAD.
func (s *Store) OpenRecoveryObject(ctx context.Context, ref storage.RecoveryObject) (io.ReadCloser, error) {
	if ref.Bucket == "" || ref.Bucket != s.bucket {
		return nil, fs.ErrNotExist
	}
	stat, err := s.client.StatObject(ctx, ref.Bucket, ref.ObjectKey, minio.StatObjectOptions{VersionID: ref.VersionID})
	if err != nil {
		resp := minio.ToErrorResponse(err)
		if resp.StatusCode == 404 {
			return nil, fs.ErrNotExist
		}
		return nil, err
	}
	if stat.Size != ref.ContentLength || stat.ETag == "" ||
		(ref.VersionID != "" && stat.VersionID != ref.VersionID) ||
		(ref.Etag != "" && strings.Trim(ref.Etag, "\"") != stat.ETag) {
		return nil, fs.ErrNotExist
	}
	opts := minio.GetObjectOptions{VersionID: stat.VersionID}
	if err := opts.SetMatchETag(stat.ETag); err != nil {
		return nil, err
	}
	return s.client.GetObject(ctx, ref.Bucket, ref.ObjectKey, opts)
}
