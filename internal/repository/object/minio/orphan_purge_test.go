package repository

import (
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"omniflow-go/internal/storage"
)

func TestPurgeStampPinsVersionAndScope(t *testing.T) {
	ref := storage.RecoveryObject{Provider: "test", Bucket: "one", ObjectKey: "target"}
	newest := minio.ObjectInfo{VersionID: "new", ETag: "newtag", Size: 3, IsLatest: true}
	old := minio.ObjectInfo{VersionID: "old", ETag: "oldtag", Size: 4}
	stamp := purgeVersionStamp(ref, []minio.ObjectInfo{newest, old})
	for _, remaining := range [][]minio.ObjectInfo{nil, {newest}, {old}, {newest, old}} {
		if !storage.IsPurgeStampSubset(purgeVersionStamp(ref, remaining), stamp) {
			t.Fatal("rejects original version subset")
		}
	}
	changed := newest
	changed.LastModified = time.Unix(1, 0)
	if storage.IsPurgeStampSubset(purgeVersionStamp(ref, []minio.ObjectInfo{changed}), stamp) {
		t.Fatal("accepted a rewritten version")
	}
	ref.Bucket = "two"
	if storage.IsPurgeStampSubset(purgeVersionStamp(ref, nil), stamp) {
		t.Fatal("accepted a different bucket")
	}
}

// TestPurgeOrphanDisposableMinIO 只使用显式指定的隔离 MinIO 和本次新建的唯一桶。
// 运行者负责在测试结束后丢弃整个临时实例。
func TestPurgeOrphanDisposableMinIO(t *testing.T) {
	endpoint := os.Getenv("OMNIFLOW_DISPOSABLE_PURGE_MINIO")
	if endpoint == "" {
		t.Skip("requires a disposable MinIO instance on loopback")
	}
	host, _, err := net.SplitHostPort(endpoint)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("requires an explicit loopback port")
	}
	newClient := func(transport http.RoundTripper) *minio.Client {
		client, err := minio.New(endpoint, &minio.Options{
			Creds: credentials.NewStaticV4("minioadmin", "minioadmin", ""), Region: "us-east-1", Transport: transport,
		})
		if err != nil {
			t.Fatal(err)
		}
		return client
	}
	client := newClient(nil)
	ctx := t.Context()
	for _, kind := range []string{"unversioned", "enabled", "suspended", "markers", "suspended-marker", "locked"} {
		t.Run(kind, func(t *testing.T) {
			bucket := "purge-test-" + uuid.NewString()
			if err := client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{ObjectLocking: kind == "locked"}); err != nil {
				t.Fatal(err)
			}
			if kind != "unversioned" && kind != "locked" {
				if err := client.EnableVersioning(ctx, bucket); err != nil {
					t.Fatal(err)
				}
			}
			store := &Store{client: client, bucket: bucket}
			const key = "example/target.bin"
			put := func(key, body string, opts minio.PutObjectOptions) minio.UploadInfo {
				info, err := client.PutObject(ctx, bucket, key, strings.NewReader(body), int64(len(body)), opts)
				if err != nil {
					t.Fatal(err)
				}
				return info
			}
			plain := minio.PutObjectOptions{}
			put(key+".extra", "neighbour", plain)
			put(key, "old", plain)
			if kind == "suspended" {
				if err := client.SuspendVersioning(ctx, bucket); err != nil {
					t.Fatal(err)
				}
			}
			lastOpts := plain
			if kind == "locked" {
				lastOpts.Mode = minio.Governance
				lastOpts.RetainUntilDate = time.Now().UTC().Add(5 * time.Minute)
			}
			info := put(key, "newdata", lastOpts)
			if kind == "suspended-marker" {
				if err := client.SuspendVersioning(ctx, bucket); err != nil {
					t.Fatal(err)
				}
			}
			if kind == "markers" || kind == "suspended-marker" {
				if err := client.RemoveObject(ctx, bucket, key, minio.RemoveObjectOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			ref := storage.RecoveryObject{ObjectKey: key, Bucket: bucket, VersionID: info.VersionID, Etag: info.ETag, ContentLength: 7}
			bad := ref
			bad.Etag = "changed"
			if _, err := store.InspectOrphanObject(ctx, bad); !errors.Is(err, errPurgeChanged) {
				t.Fatalf("wrong identity %v", err)
			}
			if kind == "locked" {
				if _, err := store.InspectOrphanObject(ctx, ref); !errors.Is(err, errPurgeLocked) {
					t.Fatalf("locked %v", err)
				}
				if _, err := client.StatObject(ctx, bucket, key, minio.StatObjectOptions{}); err != nil {
					t.Fatal(err)
				}
				return
			}
			initial, e := store.exactVersions(ctx, key)
			if e != nil || len(initial) == 0 {
				t.Fatalf("initial count %v", e)
			}
			stamp, err := store.InspectOrphanObject(ctx, ref)
			if err != nil || stamp == "" {
				t.Fatalf("preview %v", err)
			}
			// 即便旧库没有记录 ETag，预演后的同大小覆盖也必须在删除任何对象前被识别。
			if kind == "unversioned" {
				ref.Etag, ref.VersionID = "", ""
				info = put(key, "another", plain)
				if _, err := store.PurgeInspectedOrphanObject(ctx, ref, stamp); !errors.Is(err, errPurgeChanged) {
					t.Fatalf("unversioned replacement not rejected: %v", err)
				}
				newHead, err := client.StatObject(ctx, bucket, key, minio.StatObjectOptions{})
				if err != nil || newHead.ETag != info.ETag {
					t.Fatal("new content was removed")
				}
				stamp, err = store.InspectOrphanObject(ctx, ref)
				if err != nil {
					t.Fatal(err)
				}
			}
			n, err := store.PurgeInspectedOrphanObject(ctx, ref, stamp)
			if err != nil || n != len(initial) {
				t.Fatalf("delete %d %v", n, err)
			}
			n, err = store.PurgeInspectedOrphanObject(ctx, ref, stamp)
			if err != nil || n != 0 {
				t.Fatalf("retry %d %v", n, err)
			}
			if _, err := client.StatObject(ctx, bucket, key+".extra", minio.StatObjectOptions{}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
