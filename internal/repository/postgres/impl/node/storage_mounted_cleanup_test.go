package repository

import (
	"errors"
	"os"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"omniflow-go/internal/repository/postgres/impl/txctx"
	"omniflow-go/internal/storage"
)

// 使用专用、已加载资料库 schema 的独立实例，所有样例写入在本事务结束时回滚。
func TestMountedCleanupPostgres(t *testing.T) {
	dsn := os.Getenv("OMNIFLOW_MOUNTED_CLEANUP_TEST_DSN")
	if dsn == "" {
		t.Skip("requires a disposable omniflow_mounted_cleanup_test database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var dbName string
	if err := db.Raw("SELECT current_database()").Scan(&dbName).Error; err != nil || dbName != "omniflow_mounted_cleanup_test" {
		t.Fatal("requires a disposable omniflow_mounted_cleanup_test database")
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	repo := NewNodeRepository(db)
	ctx := txctx.WithTx(t.Context(), tx)
	exec := func(sql string) {
		t.Helper()
		if err := tx.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO libraries(id,name) VALUES(37,'a'),(38,'b');
		INSERT INTO nodes(id,library_id,node_type,name) VALUES(10,37,0,'root'),(20,38,0,'root');
		INSERT INTO nodes(id,library_id,parent_id,node_type,name) VALUES
		 (11,37,10,0,'review'),(101,37,11,1,'recovered-501'),(102,37,11,1,'recovered-502'),
		 (103,37,11,1,'recovered-503'),(104,37,11,1,'recovered-504'),(108,37,10,1,'shared ref');
		INSERT INTO storage_objects(id,library_id,provider,bucket,object_key,content_length) VALUES
		 (501,37,'local','a','local-file',1),(502,37,'win','b','win-file',2),
		 (503,37,'local','a','shared-file',3),(504,37,'local','a','alias-file',4),
		 (505,38,'alias','a','alias-file',4),(506,38,'win','b','local-file',1);
		INSERT INTO node_files(file_id,library_id,storage_object_id,file_size) VALUES
		 (101,37,501,1),(102,37,502,2),(103,37,503,3),(104,37,504,4),(108,37,503,3);
		UPDATE nodes SET deleted_at=now() WHERE id=108; SET CONSTRAINTS ALL IMMEDIATE;`)
	get := func() []storage.MountedCleanupObject {
		t.Helper()
		items, err := repo.PrepareMountedCleanup(ctx, 37, 11)
		if err != nil || len(items) != 4 {
			t.Fatalf("prepare: count=%d err=%v", len(items), err)
		}
		return items
	}
	items := get()
	if items[0].ID != 501 || items[0].NodeID != 101 || items[2].Shared != true || !items[3].KeepBytes {
		t.Fatalf("failed to identify bindings: %#v", items)
	}
	if _, err := repo.PrepareMountedCleanup(ctx, 37, 10); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted root: %v", err)
	}
	exec("SAVEPOINT changed")
	exec(`UPDATE nodes SET view_meta='{"coverNodeId":"101"}' WHERE id=108`)
	if _, err := repo.PrepareMountedCleanup(ctx, 37, 11); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted cover of a trashed file: %v", err)
	}
	exec("ROLLBACK TO SAVEPOINT changed")
	exec(`UPDATE nodes SET view_meta='{"__omniflow_viewer_state_v1":{"comic_archive_card":{"cover_node_id":"102"}}}' WHERE id=20`)
	if _, err := repo.PrepareMountedCleanup(ctx, 37, 11); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted externally referenced comic cover: %v", err)
	}
	exec("ROLLBACK TO SAVEPOINT changed")
	exec("UPDATE nodes SET name='replacement' WHERE id=104")
	if _, err := repo.PrepareMountedCleanup(ctx, 37, 11); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted unrelated file: %v", err)
	}
	exec("ROLLBACK TO SAVEPOINT changed")
	exec("UPDATE nodes SET deleted_at=now() WHERE id=104")
	if _, err := repo.PrepareMountedCleanup(ctx, 37, 11); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted trashed child: %v", err)
	}
	exec("ROLLBACK TO SAVEPOINT changed")
	exec(`INSERT INTO migration_tasks(id,actor_id,library_id,root_node_id,target_provider,status)
		VALUES('m','owner',38,20,'local','running');
		INSERT INTO migration_task_items(task_id,storage_object_id,source_provider,source_bucket,source_key,target_key,status)
		VALUES('m',999,'alias','other','else','local-file','pending')`)
	if _, err := repo.PrepareMountedCleanup(ctx, 37, 11); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted in-flight target: %v", err)
	}
	exec("ROLLBACK TO SAVEPOINT changed")
	ticket := storage.MountedCleanupTicket{FolderID: 11, Plan: "digest", DeleteBytesFrom: "local", KeepBytesFrom: "win", StorageBinding: "test-endpoint"}
	remove := func() {
		items[0].PurgeStamp = "synthetic-digest"
		t.Helper()
		if err := repo.DeleteMountedCleanupRecords(ctx, 37, 11, items, ticket); err != nil {
			t.Fatal(err)
		}
	}
	remove()
	exec("ROLLBACK TO SAVEPOINT changed")
	items = get()
	remove()
	var safe, bindings int64
	if err := tx.Table("storage_objects").Where("id IN (503,505) AND deleted_at IS NULL").Count(&safe).Error; err != nil || safe != 2 {
		t.Fatal("shared catalog data was modified", safe, err)
	}
	if err := tx.Table("node_files").Where("file_id=108 AND storage_object_id=503").Count(&bindings).Error; err != nil || bindings != 1 {
		t.Fatal("shared binding was modified", bindings, err)
	}
	left, tok, err := repo.PendingMountedCleanup(ctx, 37, 11)
	if err != nil || len(left) != 1 || left[0].ID != 501 || left[0].PurgeStamp != "synthetic-digest" || tok != ticket {
		t.Fatalf("pending result count=%d, err=%v, ticket=%v", len(left), err, tok)
	}
	ref, err := repo.LockPendingMountedObject(ctx, 37, ticket, 501)
	if err != nil || ref == nil || ref.ID != 501 || ref.PurgeStamp != "synthetic-digest" {
		t.Fatal(ref, err)
	}
	exec("SAVEPOINT collision")
	exec("INSERT INTO storage_objects(id,library_id,provider,bucket,object_key) VALUES(998,38,'new-alias','a','local-file')")
	if _, err := repo.LockPendingMountedObject(ctx, 37, ticket, 501); !errors.Is(err, ErrConflict) {
		t.Fatalf("missed late alias: %v", err)
	}
	exec("ROLLBACK TO SAVEPOINT collision")
	if err := repo.FinishPendingMountedObject(ctx, 37, ticket, 501); err != nil {
		t.Fatal(err)
	}
	if obj, err := repo.LockPendingMountedObject(ctx, 37, ticket, 501); obj != nil || err != nil {
		t.Fatalf("completed retry: %v %v", obj, err)
	}
	if rows, _, err := repo.PendingMountedCleanup(ctx, 37, 11); len(rows) != 0 || err != nil {
		t.Fatalf("left pending: %d %v", len(rows), err)
	}
}
