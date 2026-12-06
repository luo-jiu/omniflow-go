package repository

import (
	"errors"
	"os"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"omniflow-go/internal/repository/postgres/impl/txctx"
)

// 使用已加载项目基础 schema、上传和迁移补丁的专用数据库，所有样例均随事务回滚。
func TestMountStorageOrphansPostgres(t *testing.T) {
	dsn := os.Getenv("OMNIFLOW_MOUNT_TEST_DSN")
	if dsn == "" {
		t.Skip("requires a disposable omniflow_mount_test database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	var dbName string
	if err := db.Raw("SELECT current_database()").Scan(&dbName).Error; err != nil || dbName != "omniflow_mount_test" {
		t.Fatal("requires a disposable omniflow_mount_test database")
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	exec := func(s string) {
		t.Helper()
		if err := tx.Exec(s).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO libraries (id, name) VALUES (37, 'test'), (38, 'other');
		INSERT INTO nodes(id,library_id,node_type,name) VALUES(70000,37,0,'root');
		INSERT INTO nodes(id,library_id,parent_id,node_type,name) VALUES(70001,37,70000,1,'existing');
		UPDATE nodes SET deleted_at=now() WHERE id=70001;
		INSERT INTO storage_objects(id,library_id,provider,bucket,object_key,content_length,content_type) VALUES
		(101,37,'one','local','libraries/38/moved',7,'image/jpeg'), (102,37,'two','win','old.MP4',0,NULL),
		(103,37,'one','local','recycled',1,NULL),(104,37,'one','local','upload',1,NULL),
		(105,37,'one','local','migration',1,NULL),(106,37,'one','local','ambiguous',1,NULL),
		(107,38,'another','local','ambiguous',1,NULL),(108,37,'one','old-bucket','changed',1,NULL),
		(109,37,'two','win','gone',1,NULL),(110,37,'one','local','versioned',1,NULL);
		UPDATE storage_objects SET deleted_at=now() WHERE id=109;
		UPDATE storage_objects SET version_id='historic' WHERE id=110;
		INSERT INTO storage_objects(id,library_id,provider,bucket,object_key,content_length)
		SELECT 1000+i,37,'two','win','page/'||i||'.dat',1 FROM generate_series(1,300) i;
		INSERT INTO node_files(file_id,library_id,storage_object_id) VALUES(70001,37,103);
		INSERT INTO upload_sessions(id,library_id,actor_id,storage_key,file_name,file_size,content_type,storage_provider,mode,part_size,expires_at)
		VALUES('stale',37,'owner','upload','work',1,'text/plain','one','single',1,now()-interval '1 day');
		INSERT INTO migration_tasks(id,actor_id,library_id,root_node_id,target_provider,status) VALUES('active','owner',37,70000,'two','running');
		INSERT INTO migration_task_items(task_id,storage_object_id,source_provider,source_bucket,source_key,target_key,status)
		VALUES('active',105,'one','local','migration','target','pending')`)
	repo := NewNodeRepository(db)
	ctx := txctx.WithTx(t.Context(), tx)
	buckets := map[string]string{"one": "local", "two": "win"}
	mount := func() (uint64, int64, int64, int64, error) {
		return repo.MountStorageOrphans(ctx, 37, "restored", buckets)
	}
	exec("SAVEPOINT preview")
	folder, count, bytes, skipped, err := mount()
	if err != nil || folder == 0 || count != 302 || bytes != 307 || skipped != 5 {
		t.Fatalf("mount: %d %d %d %d %v", folder, count, bytes, skipped, err)
	}
	exec("ROLLBACK TO SAVEPOINT preview")
	var total int64
	if err := tx.Table("node_files").Count(&total).Error; err != nil || total != 1 {
		t.Fatalf("preview persisted bindings: %d, %v", total, err)
	}
	folder, count, _, _, err = mount()
	if err != nil || folder == 0 || count != 302 {
		t.Fatal(folder, count, err)
	}
	if err := tx.Raw(`SELECT count(*) FROM nodes n JOIN node_files f ON f.file_id=n.id
		WHERE n.parent_id=? AND n.library_id=37 AND f.library_id=37
		AND n.name='recovered-'||f.storage_object_id
		AND (f.storage_object_id>1000 OR (n.ext='jpg' AND f.file_size=7 AND f.mime_type='image/jpeg')
		    OR (n.ext='mp4' AND f.file_size=0))`, folder).Scan(&total).Error; err != nil || total != 302 {
		t.Fatal(total, err)
	}
	if folder, count, _, skipped, err = mount(); err != nil || folder != 0 || count != 0 || skipped != 5 {
		t.Fatal(folder, count, skipped, err)
	}
	exec("DELETE FROM upload_sessions WHERE id='stale'")
	if _, _, _, _, err := mount(); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected existing folder conflict, got %v", err)
	}
	exec("SET CONSTRAINTS ALL IMMEDIATE")
}
