package storage

import (
	"context"
	"io"
)

// RecoveryObject is an existing catalog entry. Its physical locator stays server-side.
type RecoveryObject struct {
	ID                              int64
	Provider, Bucket, ObjectKey     string
	VersionID, Etag, ChecksumSha256 string
	ContentLength                   int64
	// PurgeStamp 仅在已解绑并等待物理清理时使用，绑定预检看到的版本。
	PurgeStamp string
}

type RecoveryReader interface {
	OpenRecoveryObject(context.Context, RecoveryObject) (io.ReadCloser, error)
}
