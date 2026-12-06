package usecase

import (
	"context"
	"errors"
	"os"
	"strconv"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/config"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/storage"
)

// 在提交前撤销本次授权，以验证已写入的目录和引用随事务一起回滚。
type revokeOnAttachRecheck struct {
	*authz.LibraryAuthorizer
	grants *authz.LibraryUnlocks
	checks int
}

func (a *revokeOnAttachRecheck) AuthorizeLibraryContent(ctx context.Context, principal actor.Actor, libraryID uint64) (int64, error) {
	a.checks++
	if a.checks == 2 {
		a.grants.RevokeGrant(ctx, 42, libraryID)
	}
	return a.LibraryAuthorizer.AuthorizeLibraryContent(ctx, principal, libraryID)
}

// 独立的 PostgreSQL 需预先装载项目 schema。只接受显式给定的本机临时端口及专用数据库名。
func TestAttachStorageOrphansPostgres(t *testing.T) {
	rawPort := os.Getenv("OMNIFLOW_ATTACH_TEST_PORT")
	if rawPort == "" {
		t.Skip("requires disposable omniflow_attach_test PostgreSQL")
	}
	port, err := strconv.ParseUint(rawPort, 10, 16)
	if err != nil || port == 0 {
		t.Fatal("invalid test port")
	}
	dsn := "host=127.0.0.1 port=" + strconv.FormatUint(port, 10) + " user=postgres dbname=omniflow_attach_test sslmode=disable"
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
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
	t.Cleanup(func() { _ = tx.Rollback().Error })
	exec := func(q string) {
		t.Helper()
		if err := tx.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	count := func(q string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := tx.Raw(q, args...).Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}

	exec("INSERT INTO users(id,username,password_hash) VALUES (42,'sample-owner','unused')")
	exec("INSERT INTO libraries(id,user_id,name,access_lock_public_key,access_lock_version) VALUES (70,42,'sample',decode(repeat('00',65),'hex'),2)")
	exec("INSERT INTO nodes(id,library_id,node_type,name) VALUES (701,70,0,'root')")
	exec(`INSERT INTO storage_objects(id,library_id,provider,bucket,object_key,content_type,content_length)
		VALUES (801,70,'fixture-a','a','libraries/70/item-a.jpg','image/jpeg',4010),
		       (802,70,'fixture-b','b','libraries/70/item-b.txt','text/plain',90)`)
	const refs = "SELECT count(*) FROM node_files WHERE library_id=70"
	const folders = "SELECT count(*) FROM nodes WHERE parent_id=701 AND node_type=0 AND deleted_at IS NULL"
	const orphans = "SELECT count(*) FROM storage_objects s WHERE s.library_id=70 AND NOT EXISTS (SELECT 1 FROM node_files f WHERE f.storage_object_id=s.id)"
	const rev = "SELECT tree_revision FROM library_tree_revisions WHERE library_id=70"
	initialRev := count(rev)
	grants := authz.NewLibraryUnlocks()
	auth := authz.NewLibraryAuthorizerWithAccessLocks(repository.NewLibraryRepository(tx), grants)
	scope := authz.LibraryUnlockScope{OwnerID: 42, LibraryID: 70, Version: 2}
	grant := func() context.Context {
		t.Helper()
		proof, _, err := grants.IssueGrant(scope)
		if err != nil {
			t.Fatal(err)
		}
		return authz.WithLibraryUnlockProof(t.Context(), proof)
	}
	registry := storage.NewStorageRegistry()
	_, err = registry.Reload(&config.StorageConfig{DefaultProvider: "fixture-a", Providers: map[string]config.ProviderConfig{
		"fixture-a": {Type: "MINIO", Bucket: "a", Endpoint: "unused.invalid"},
		"fixture-b": {Type: "MINIO", Bucket: "b", Endpoint: "unused.invalid"},
	}}, func(string, config.ProviderConfig) (storage.ObjectStorage, func(), error) {
		// 没有对象存储实例；触发网络/正文读取会导致测试失败。
		return nil, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	nodes := NewNodeUseCase(repository.NewNodeRepository(tx), repository.NewTransactor(tx), auth, nil)
	dir := NewDirectoryUseCase(nodes, registry, auth, nil)
	cmd := AttachStorageOrphansCommand{Actor: actor.Actor{Kind: actor.KindUser, ID: "42"}, LibraryID: 70, FolderName: "挂载核对", DryRun: true}
	got, err := dir.AttachStorageOrphans(grant(), cmd)
	if err != nil || got.Attached != 2 || got.Bytes != 4100 || got.FolderID != 0 || !got.DryRun || got.Skipped != 0 {
		t.Fatalf("dry run: result=%+v err=%v", got, err)
	}
	assertRollback := func() {
		t.Helper()
		if count(refs) != 0 || count(folders) != 0 || count(orphans) != 2 || count(rev) != initialRev {
			t.Fatal("uncommitted operation altered nodes, references or tree revision")
		}
	}
	assertRollback()
	cmd.DryRun = false
	dir.authorizer = &revokeOnAttachRecheck{LibraryAuthorizer: auth, grants: grants}
	if _, err := dir.AttachStorageOrphans(grant(), cmd); !errors.Is(err, authz.ErrLibraryLocked) {
		t.Fatalf("authorization revoked during attach: %v", err)
	}
	assertRollback()
	dir.authorizer = auth
	ctx := grant()
	got, err = dir.AttachStorageOrphans(ctx, cmd)
	if err != nil || got.Attached != 2 || got.Bytes != 4100 || got.FolderID == 0 || got.DryRun || got.Skipped != 0 {
		t.Fatalf("attach: result=%+v err=%v", got, err)
	}
	exec("SET CONSTRAINTS ALL IMMEDIATE")
	valid := count(`SELECT count(*) FROM node_files f JOIN nodes n ON n.id=f.file_id
		JOIN storage_objects s ON s.id=f.storage_object_id
		WHERE n.parent_id=? AND n.library_id=70 AND f.library_id=s.library_id AND s.library_id=70
		  AND n.node_type=1 AND s.id IN (801,802) AND s.content_length=f.file_size AND s.content_type=f.mime_type`, got.FolderID)
	if valid != 2 || count(refs) != 2 || count(folders) != 1 || count(orphans) != 0 || count(rev) <= initialRev {
		t.Fatal("new directory does not map both original objects, or tree state is inconsistent")
	}
	got, err = dir.AttachStorageOrphans(ctx, cmd)
	if err != nil || got.Attached != 0 || got.FolderID != 0 || count(refs) != 2 || count(folders) != 1 {
		t.Fatalf("retry created more records: result=%+v err=%v", got, err)
	}
}
