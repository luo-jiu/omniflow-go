package usecase

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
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

type cleanupTestStore struct {
	storage.ObjectStorage
	stamps   map[int64]string
	failID   int64
	inspects []int64
	removals []int64
}

func (s *cleanupTestStore) InspectOrphanObject(_ context.Context, ref storage.RecoveryObject) (string, error) {
	s.inspects = append(s.inspects, ref.ID)
	if stamp, ok := s.stamps[ref.ID]; ok {
		return stamp, nil
	}
	return "", errors.New("unknown fixture")
}

func (s *cleanupTestStore) PurgeInspectedOrphanObject(_ context.Context, ref storage.RecoveryObject, stamp string) (int, error) {
	s.removals = append(s.removals, ref.ID)
	if ref.ID == s.failID {
		return 0, errors.New("injected outage")
	}
	if stamp == "" || stamp != ref.PurgeStamp || !storage.IsPurgeStampSubset(s.stamps[ref.ID], stamp) {
		return 0, errors.New("fixture identity changed")
	}
	delete(s.stamps, ref.ID)
	return 1, nil
}

// 使用独立库、真正提交的事务和内存对象存储，验证服务中断后仍可凭持久回执恢复。
func TestCleanupMountedStorageInterruptionPostgres(t *testing.T) {
	rawPort := os.Getenv("OMNIFLOW_CLEANUP_WORKFLOW_TEST_PORT")
	if rawPort == "" {
		t.Skip("requires disposable omniflow_cleanup_workflow_test PostgreSQL")
	}
	port, err := strconv.ParseUint(rawPort, 10, 16)
	if err != nil || port == 0 {
		t.Fatal("invalid fixture port")
	}
	dsn := fmt.Sprintf("host=127.0.0.1 port=%d user=postgres dbname=omniflow_cleanup_workflow_test sslmode=disable", port)
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	err = db.Transaction(func(tx *gorm.DB) error {
		return tx.Exec(`INSERT INTO users(id,username,password_hash) VALUES(92,'cleanup-fixture-owner','unused');
			INSERT INTO libraries(id,user_id,name,access_lock_public_key,access_lock_version)
				VALUES(72,92,'sample',decode(repeat('00',65),'hex'),2);
			INSERT INTO nodes(id,library_id,node_type,name) VALUES(710,72,0,'root');
			INSERT INTO nodes(id,library_id,parent_id,node_type,name) VALUES
				(711,72,710,0,'review'),(712,72,711,1,'recovered-820'),(713,72,711,1,'recovered-821'),
				(714,72,711,1,'recovered-822'),(715,72,711,1,'recovered-823'),(716,72,710,1,'shared');
			INSERT INTO storage_objects(id,library_id,provider,bucket,object_key,content_length) VALUES
				(820,72,'local','a','first',10),(821,72,'local','a','second',20),
				(822,72,'win','b','remote',30),(823,72,'local','a','shared',40);
			INSERT INTO node_files(file_id,library_id,storage_object_id,file_size) VALUES
				(712,72,820,10),(713,72,821,20),(714,72,822,30),(715,72,823,40),(716,72,823,40)`).Error
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		err := db.Transaction(func(tx *gorm.DB) error {
			return tx.Exec("DELETE FROM libraries WHERE id=72; DELETE FROM users WHERE id=92").Error
		})
		if err != nil {
			t.Error(err)
		}
	})
	count := func(query string, want int64) {
		t.Helper()
		var got int64
		if err := db.Raw(query).Scan(&got).Error; err != nil || got != want {
			t.Fatalf("count %q: got %d, want %d, err %v", query, got, want, err)
		}
	}
	local := &cleanupTestStore{stamps: map[int64]string{820: "a1", 821: "scope-b.new.old", 823: "shared-v1"}}
	win := &cleanupTestStore{stamps: map[int64]string{822: "retained-v1"}}
	registry := storage.NewStorageRegistry()
	_, err = registry.Reload(&config.StorageConfig{DefaultProvider: "local", Providers: map[string]config.ProviderConfig{
		"local": {Type: "MINIO", Bucket: "a", Endpoint: "local.invalid"},
		"win":   {Type: "MINIO", Bucket: "b", Endpoint: "win.invalid"},
	}}, func(name string, _ config.ProviderConfig) (storage.ObjectStorage, func(), error) {
		if name == "win" {
			return win, nil, nil
		}
		return local, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	grants := authz.NewLibraryUnlocks()
	scope := authz.LibraryUnlockScope{OwnerID: 92, LibraryID: 72, Version: 2}
	proof, _, err := grants.IssueGrant(scope)
	if err != nil {
		t.Fatal(err)
	}
	ctx := authz.WithLibraryUnlockProof(t.Context(), proof)
	service := func() *DirectoryUseCase {
		auth := authz.NewLibraryAuthorizerWithAccessLocks(repository.NewLibraryRepository(db), grants)
		nodes := NewNodeUseCase(repository.NewNodeRepository(db), repository.NewTransactor(db), auth, nil)
		return NewDirectoryUseCase(nodes, registry, auth, nil)
	}
	dir := service()
	cmd := MountedStorageCleanupCommand{Actor: actor.Actor{Kind: actor.KindUser, ID: "92"},
		LibraryID: 72, FolderID: 711, DeleteBytesFrom: "local", KeepBytesFrom: "win", DryRun: true}
	preview, err := dir.CleanupMountedStorage(ctx, cmd)
	if err != nil || preview.Files != 4 || preview.CatalogRecords != 3 || preview.LocalObjects != 2 ||
		preview.LocalBytes != 30 || preview.RetainedObjects != 1 || preview.RetainedBytes != 30 ||
		preview.SharedObjects != 1 || preview.Resuming || preview.Pending != 0 || len(preview.Plan) != 64 {
		t.Fatalf("preview: %+v, %v", preview, err)
	}
	cmd.DryRun, cmd.Plan = false, preview.Plan
	local.stamps[821] = "replacement"
	if _, err := dir.CleanupMountedStorage(ctx, cmd); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted a different physical object: %v", err)
	}
	count("SELECT count(*) FROM nodes WHERE parent_id=711", 4)
	count("SELECT count(*) FROM storage_objects WHERE library_id=72 AND deleted_at IS NULL", 4)
	if len(local.removals) != 0 {
		t.Fatalf("removed bytes before approved plan: %v", local.removals)
	}
	local.stamps[821], local.failID = "scope-b.new.old", 821
	if _, err := dir.CleanupMountedStorage(ctx, cmd); !errors.Is(err, ErrRecoveryUnavailable) {
		t.Fatalf("injected outage: %v", err)
	}
	count("SELECT count(*) FROM nodes WHERE id=711 OR parent_id=711", 0)
	count("SELECT count(*) FROM storage_objects WHERE id IN(820,822)", 0)
	count("SELECT count(*) FROM storage_objects WHERE id=821 AND deleted_at IS NOT NULL", 1)
	if !slices.Equal(local.removals, []int64{820, 821}) || len(local.stamps) != 2 {
		t.Fatalf("partial progress: %v, %v", local.removals, local.stamps)
	}
	dir = service()
	cmd.DryRun, cmd.Plan = true, ""
	if _, err := dir.CleanupMountedStorage(t.Context(), cmd); !errors.Is(err, authz.ErrLibraryLocked) {
		t.Fatalf("resumed without unlocking: %v", err)
	}
	local.stamps[821] = "scope-b.replacement"
	if _, err := dir.CleanupMountedStorage(ctx, cmd); !errors.Is(err, ErrConflict) {
		t.Fatalf("preview accepted a replacement during interruption: %v", err)
	}
	count("SELECT count(*) FROM storage_objects WHERE id=821 AND deleted_at IS NOT NULL", 1)
	local.stamps[821] = "scope-b.new"
	resume, err := dir.CleanupMountedStorage(ctx, cmd)
	if err != nil || !resume.Resuming || !resume.DryRun || resume.Pending != 1 || resume.LocalBytes != 20 ||
		resume.LocalObjects != 1 || resume.Plan != preview.Plan || len(local.removals) != 2 {
		t.Fatalf("resume preview: %+v, %v", resume, err)
	}
	local.failID = 0
	cmd.DryRun, cmd.Plan = false, resume.Plan
	done, err := dir.CleanupMountedStorage(ctx, cmd)
	if err != nil || !done.Resuming || done.DryRun || done.Pending != 0 || done.LocalObjects != 1 || done.Plan != preview.Plan {
		t.Fatalf("completion: %+v, %v", done, err)
	}
	count("SELECT count(*) FROM storage_objects WHERE library_id=72", 1)
	count("SELECT count(*) FROM node_files WHERE file_id=716 AND storage_object_id=823", 1)
	if !slices.Equal(local.removals, []int64{820, 821, 821}) || len(local.stamps) != 1 || local.stamps[823] != "shared-v1" ||
		slices.Contains(local.inspects, 823) || len(win.inspects) != 0 || len(win.removals) != 0 || win.stamps[822] != "retained-v1" {
		t.Fatalf("unexpected storage access: local=%+v win=%+v", local, win)
	}
}
