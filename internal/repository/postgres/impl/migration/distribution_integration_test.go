package repository

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"

	domain "omniflow-go/internal/domain/migration"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestLogicalFilesAndDistinctStorageObjects(t *testing.T) {
	dsn := os.Getenv("OMNIFLOW_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("OMNIFLOW_TEST_POSTGRES_DSN is not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()

	// 临时表遮蔽同名业务表。两个文件引用同一对象，另一对象与它大小相同。
	for _, stmt := range []string{
		"CREATE TEMP TABLE nodes (id bigint PRIMARY KEY, parent_id bigint, library_id bigint, node_type smallint, deleted_at timestamptz)",
		"CREATE TEMP TABLE node_files (file_id bigint PRIMARY KEY, library_id bigint, storage_object_id bigint, file_size bigint)",
		"CREATE TEMP TABLE storage_objects (id bigint PRIMARY KEY, library_id bigint, provider text, bucket text, content_length bigint, deleted_at timestamptz)",
		`INSERT INTO nodes VALUES
			(10,NULL,43,0,NULL),(11,10,43,1,NULL),(12,10,43,1,NULL),(13,10,43,1,NULL),(14,10,43,1,NULL),
			(15,10,43,1,NULL),(16,10,43,1,NULL),(17,10,43,0,now()),(18,17,43,1,NULL),(19,10,43,0,NULL),
			(20,10,44,1,NULL),(21,10,43,1,now()),(22,10,43,1,NULL),
			(23,19,43,0,NULL),(24,17,43,0,NULL),(25,10,44,0,NULL)`,
		`INSERT INTO storage_objects VALUES
			(101,43,'p1','alpha',9,NULL),(102,43,'p1','beta',9,NULL),(103,43,'p2','alpha',2,NULL),
			(104,43,'p2','alpha',7,now()),(105,44,'p3','alpha',91,NULL),(106,43,'p1','',5,NULL)`,
		`INSERT INTO node_files VALUES
			(11,43,101,9),(12,43,101,9),(13,43,102,9),(14,43,103,2),(16,43,104,7),
			(18,43,103,2),(20,44,105,91),(21,43,101,9),(22,43,106,5)`,
	} {
		if err := tx.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	repo := NewMigrationRepository(tx)
	ctx := context.Background()
	buckets, err := repo.CountBucketDistribution(ctx, 43, 10)
	expectedBuckets := []domain.BucketFileUsage{
		{FileCount: 2, TotalBytes: 7, UnknownSizeFileCount: 1},
		{Provider: "p1", FileCount: 1, TotalBytes: 5},
		{Provider: "p1", Bucket: "alpha", FileCount: 2, TotalBytes: 18},
		{Provider: "p1", Bucket: "beta", FileCount: 1, TotalBytes: 9},
		{Provider: "p2", Bucket: "alpha", FileCount: 1, TotalBytes: 2},
	}
	if err != nil || buckets.SubfolderCount != 2 || !slices.Equal(buckets.ByBucket, expectedBuckets) {
		t.Fatalf("logical file usage: got %+v, err %v", buckets, err)
	}
	objects, err := repo.CountStorageDistribution(ctx, 43, 10)
	expectedObjects := []domain.ProviderDistribution{
		{Provider: "p1", FileCount: 3, TotalBytes: 23},
		{Provider: "p2", FileCount: 1, TotalBytes: 2},
	}
	if err != nil || !slices.Equal(objects, expectedObjects) {
		t.Fatalf("physical object usage: got %+v, err %v", objects, err)
	}
	for root, wantSubfolders := range map[int64]int64{19: 1, 23: 0} {
		got, err := repo.CountBucketDistribution(ctx, 43, root)
		if err != nil || got.SubfolderCount != wantSubfolders || len(got.ByBucket) != 0 {
			t.Errorf("folder-only subtree %d: got %+v, err %v", root, got, err)
		}
	}
	if file, err := repo.CountBucketDistribution(ctx, 43, 11); err != nil || file.SubfolderCount != 0 || len(file.ByBucket) != 1 {
		t.Fatalf("single file: got %+v, err %v", file, err)
	}
	for _, inaccessible := range []int64{17, 20, 9999} {
		if _, err := repo.CountBucketDistribution(ctx, 43, inaccessible); !errors.Is(err, ErrNotFound) {
			t.Errorf("unavailable node %d: got %v, expected not found", inaccessible, err)
		}
	}
}
