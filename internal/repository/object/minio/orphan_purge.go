package repository

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"omniflow-go/internal/storage"
)

var _ storage.OrphanPurger = (*Store)(nil)

var errPurgeChanged = errors.New("storage object identity changed or could not be verified")
var errPurgeLocked = errors.New("storage object is retained or under legal hold")

// InspectOrphanObject 核对清理范围和保留策略；摘要绑定具体对象及其全部版本，空对象也有确定的摘要。
func (s *Store) InspectOrphanObject(ctx context.Context, ref storage.RecoveryObject) (string, error) {
	versions, err := s.inspectPurgeVersions(ctx, ref)
	if err != nil {
		return "", err
	}
	return purgeVersionStamp(ref, versions), nil
}

// PurgeInspectedOrphanObject 只删除与预演摘要仍然一致的对象，最后复查全部版本和当前内容。
func (s *Store) PurgeInspectedOrphanObject(ctx context.Context, ref storage.RecoveryObject, stamp string) (int, error) {
	versions, err := s.inspectPurgeVersions(ctx, ref)
	if err != nil {
		return 0, err
	}
	if !storage.IsPurgeStampSubset(purgeVersionStamp(ref, versions), stamp) {
		return 0, errPurgeChanged
	}
	if len(versions) == 0 {
		return 0, nil
	}
	// 优先清旧版本，保留用于重试核对的最新内容和遮挡旧内容的删除标记到最后。
	for i := len(versions) - 1; i >= 0; i-- {
		v := versions[i]
		if v.VersionID == "" || v.VersionID == "null" {
			// null 版本可以原地改写。调用方互斥所有应用写入，并在删除前复核当前身份。
			if v.IsDeleteMarker {
				if err := s.checkNullPurgeMarker(ctx, ref.ObjectKey, v); err != nil {
					return 0, err
				}
			} else if err := s.checkPurgeVersion(ctx, ref.ObjectKey, v); err != nil {
				return 0, err
			}
			if err := s.removeNullPurgeVersion(ctx, ref.ObjectKey, v.ETag); err != nil {
				return 0, err
			}
		} else if err := s.client.RemoveObject(ctx, s.bucket, ref.ObjectKey, minio.RemoveObjectOptions{VersionID: v.VersionID}); err != nil {
			return 0, err
		}
	}
	remaining, err := s.exactVersions(ctx, ref.ObjectKey)
	if err != nil {
		return 0, err
	}
	if len(remaining) != 0 {
		return 0, errPurgeChanged
	}
	if err := s.verifyCurrentAbsent(ctx, ref.ObjectKey); err != nil {
		return 0, err
	}
	return len(versions), nil
}

func (s *Store) inspectPurgeVersions(ctx context.Context, ref storage.RecoveryObject) ([]minio.ObjectInfo, error) {
	key := ref.ObjectKey
	if s.bucket == "" || s.bucket != ref.Bucket || key == "" || key == "." || key == ".." ||
		path.Clean(key) != key || strings.HasPrefix(key, "/") || strings.Contains(key, "\\") {
		return nil, errPurgeChanged
	}
	versions, err := s.exactVersions(ctx, key)
	if err != nil {
		return nil, err
	}
	if len(versions) == 0 {
		return nil, s.verifyCurrentAbsent(ctx, key)
	}
	// S3 按从新到旧顺序返回版本；删除标记后面的最新内容仍应与登记身份一致。
	checkedContent := false
	for i, v := range versions {
		if v.IsLatest != (i == 0) || (v.VersionID == "" && len(versions) > 1) {
			return nil, errPurgeChanged
		}
		if v.IsDeleteMarker {
			if v.VersionID == "" {
				return nil, errPurgeChanged
			}
			continue
		}
		if !checkedContent {
			if v.Size != ref.ContentLength || (ref.VersionID != "" && v.VersionID != ref.VersionID) ||
				(ref.Etag != "" && strings.Trim(ref.Etag, "\"") != v.ETag) {
				return nil, errPurgeChanged
			}
			checkedContent = true
		}
		if err := s.checkPurgeVersion(ctx, key, v); err != nil {
			return nil, err
		}
	}
	return versions, nil
}

func (s *Store) checkPurgeVersion(ctx context.Context, key string, v minio.ObjectInfo) error {
	head, err := s.client.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{VersionID: v.VersionID})
	if err != nil {
		return err
	}
	if v.ETag == "" || v.ETag != head.ETag || v.Size != head.Size ||
		!v.LastModified.Truncate(time.Second).Equal(head.LastModified.Truncate(time.Second)) ||
		(v.VersionID != head.VersionID && !(v.VersionID == "null" && head.VersionID == "")) {
		return errPurgeChanged
	}
	if strings.EqualFold(head.Metadata.Get("X-Amz-Object-Lock-Legal-Hold"), "ON") {
		return errPurgeLocked
	}
	if until := head.Metadata.Get("X-Amz-Object-Lock-Retain-Until-Date"); until != "" {
		date, err := time.Parse(time.RFC3339Nano, until)
		if err != nil || date.After(time.Now()) {
			return errPurgeLocked
		}
	}
	return nil
}

// 暂停版本控制时可以出现可变的 null 删除标记，HEAD 无法读取标记的修改时间。
func (s *Store) checkNullPurgeMarker(ctx context.Context, key string, expected minio.ObjectInfo) error {
	versions, err := s.exactVersions(ctx, key)
	if err != nil {
		return err
	}
	for _, v := range versions {
		if v.IsDeleteMarker && v.VersionID == "null" && v.LastModified.Equal(expected.LastModified) {
			return nil
		}
	}
	return errPurgeChanged
}

func purgeVersionStamp(ref storage.RecoveryObject, versions []minio.ObjectInfo) string {
	// 首项绑定 provider、桶和完整 key，其余按新到旧记录各个版本的独立指纹。
	scope := fmt.Sprintf("%q %q %q", ref.Provider, ref.Bucket, ref.ObjectKey)
	digests := []string{fmt.Sprintf("%x", sha256.Sum256([]byte(scope)))}
	for _, v := range versions {
		fields := fmt.Sprintf("%q %q %d %s %t", v.VersionID, v.ETag, v.Size, v.LastModified.UTC().Format(time.RFC3339Nano), v.IsDeleteMarker)
		digests = append(digests, fmt.Sprintf("%x", sha256.Sum256([]byte(fields))))
	}
	return strings.Join(digests, ".")
}

var purgeHTTPClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// 当前 SDK 未暴露 DELETE 的 If-Match 参数。签名包含版本与 ETag，并且只向固定的内部存储地址发送一次。
// 旧版 MinIO 会忽略该条件，因此调用方仍须排除同一可变键上的并发写入。
func (s *Store) removeNullPurgeVersion(ctx context.Context, key, etag string) error {
	// 删除标记没有 ETag。其身份已由版本列表复核。
	header := make(http.Header)
	if etag != "" {
		header.Set("If-Match", `"`+etag+`"`)
	}
	u, err := s.client.PresignHeader(ctx, http.MethodDelete, s.bucket, key, time.Minute, url.Values{"versionId": {"null"}}, header)
	if err != nil {
		return errors.New("could not sign conditional object deletion")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u.String(), nil)
	if err != nil {
		return errors.New("could not prepare conditional object deletion")
	}
	req.Header = header
	resp, err := purgeHTTPClient.Do(req)
	if err != nil {
		// http.Client 错误包含预签名 URL，不能上抛。
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("object deletion request failed")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusPreconditionFailed {
		return errPurgeChanged
	}
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("object deletion returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (s *Store) exactVersions(ctx context.Context, key string) ([]minio.ObjectInfo, error) {
	var versions []minio.ObjectInfo
	read, cancel := context.WithCancel(ctx)
	defer cancel()
	opts := minio.ListObjectsOptions{Prefix: key, Recursive: true, WithVersions: true}
	for version := range s.client.ListObjects(read, s.bucket, opts) {
		if version.Err != nil {
			return nil, version.Err
		}
		if version.Key == key {
			versions = append(versions, version)
		}
	}
	return versions, ctx.Err()
}

func (s *Store) verifyCurrentAbsent(ctx context.Context, key string) error {
	_, err := s.client.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	if err == nil {
		return errPurgeChanged
	}
	resp := minio.ToErrorResponse(err)
	if resp.Code == "NoSuchKey" && resp.StatusCode == 404 {
		return nil
	}
	return err
}
