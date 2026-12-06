package usecase

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"testing"
	"time"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/config"
	domain "omniflow-go/internal/domain/migration"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/storage"

	"gorm.io/gorm"
)

// 对象正文仅驻留在内存。卡住指定对象的校验，可以在上传完成、切换文件引用前取消。
type batchMigrationStore struct {
	storage.ObjectStorage
	objects   map[string]string
	corrupt   string
	blockStat string
	checking  chan struct{}
}

func (s *batchMigrationStore) Bucket() string { return "test" }

func (s *batchMigrationStore) GetObject(_ context.Context, key string) (io.ReadCloser, storage.ObjectInfo, error) {
	data, ok := s.objects[key]
	if !ok {
		return nil, storage.ObjectInfo{}, fmt.Errorf("missing object %q", key)
	}
	reader := directoryContentTestObject{bytes.NewReader([]byte(data))}
	return reader, storage.ObjectInfo{Size: int64(len(data))}, nil
}

func (s *batchMigrationStore) Upload(_ context.Context, key string, r io.Reader, _ int64, _ string) error {
	b, err := io.ReadAll(r)
	if err == nil {
		s.objects[key] = string(b)
	}
	return err
}

func (s *batchMigrationStore) StatObject(ctx context.Context, key string) (storage.ObjectInfo, error) {
	if key == s.blockStat {
		close(s.checking)
		<-ctx.Done()
		return storage.ObjectInfo{}, ctx.Err()
	}
	body, ok := s.objects[key]
	if !ok {
		return storage.ObjectInfo{}, fmt.Errorf("missing object %q", key)
	}
	n := len(body)
	if key == s.corrupt {
		n++
	}
	return storage.ObjectInfo{Size: int64(n)}, nil
}

func (s *batchMigrationStore) Delete(_ context.Context, key string) error {
	delete(s.objects, key)
	return nil
}

const migrationFixtureLibrary, migrationFixtureFolder = 43, 20

type mixedMigrationFixture struct {
	ctx        context.Context
	db         *gorm.DB
	src, dst   *batchMigrationStore
	registry   *storage.StorageRegistry
	repo       *repository.MigrationRepository
	uc         *MigrationUseCase
	dir        *DirectoryUseCase
	principal  actor.Actor
	taskID     string
	totalBytes int64
}

func seedMigrationFiles(t *testing.T, db *gorm.DB, count int) (map[string]string, int64) {
	t.Helper()
	const libraryID, folderID = migrationFixtureLibrary, migrationFixtureFolder
	objects := make(map[string]string)
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := db.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE nodes (id bigint PRIMARY KEY, parent_id bigint, library_id bigint,
		node_type smallint, name text, deleted_at timestamptz)`)
	exec(`CREATE TABLE node_files (file_id bigint PRIMARY KEY, library_id bigint,
		storage_object_id bigint NOT NULL, file_size bigint, mime_type text, updated_at timestamptz)`)
	exec(`CREATE TABLE storage_objects (id bigserial PRIMARY KEY, library_id bigint, provider text, bucket text,
		object_key text, version_id text, etag text, checksum_sha256 text, storage_class text, content_length bigint,
		content_type text, extra jsonb DEFAULT '{}', deleted_at timestamptz, created_at timestamptz DEFAULT now(),
		updated_at timestamptz DEFAULT now())`)
	exec("INSERT INTO nodes VALUES (?,NULL,?,0,'folder',NULL)", folderID, libraryID)
	var totalBytes int64
	for i := int64(101); i < 101+int64(count); i++ {
		key := fmt.Sprintf("original-%d.bin", i)
		body := fmt.Sprintf("sample content %d", i)
		objects[key] = body
		totalBytes += int64(len(body))
		exec(`INSERT INTO storage_objects(id,library_id,provider,bucket,object_key,content_length,content_type)
			VALUES (?,?,'src','test',?,?,'application/octet-stream')`, i, libraryID, key, len(body))
		exec("INSERT INTO nodes VALUES (?,?,?,1,?,NULL)", i+100, folderID, libraryID, key)
		exec("INSERT INTO node_files VALUES (?,?,?,?, 'application/octet-stream',now())", i+100, libraryID, i, len(body))
	}
	return objects, totalBytes
}

func newMixedMigrationFixture(t *testing.T, count int) *mixedMigrationFixture {
	t.Helper()
	db := migrationStateDB(t)
	ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(stop)
	objects, totalBytes := seedMigrationFiles(t, db, count)
	src := &batchMigrationStore{objects: objects}
	dst := &batchMigrationStore{objects: make(map[string]string), checking: make(chan struct{})}
	registry := storage.NewStorageRegistry()
	provider := config.ProviderConfig{Type: "MINIO", Endpoint: "example.invalid", Bucket: "test"}
	stores := map[string]storage.ObjectStorage{"src": src, "dst": dst}
	_, err := registry.Reload(&config.StorageConfig{DefaultProvider: "src",
		Providers: map[string]config.ProviderConfig{"src": provider, "dst": provider}},
		func(alias string, _ config.ProviderConfig) (storage.ObjectStorage, func(), error) {
			return stores[alias], nil, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	tx := repository.NewTransactor(db)
	repo := repository.NewMigrationRepository(db)
	uc := NewMigrationUseCase(repo, registry, nil, nil, tx, nil)
	principal := actor.Actor{ID: "owner", Kind: actor.KindUser}
	result, err := uc.Enqueue(ctx, EnqueueMigrationCommand{
		Actor: principal, LibraryID: migrationFixtureLibrary, RootNodeID: migrationFixtureFolder, TargetProvider: "dst",
	})
	if err != nil || result.Task.TotalObjects != int32(count) || result.Task.TotalBytes != totalBytes {
		t.Fatalf("enqueued %+v, err=%v", result.Task, err)
	}

	dir := NewDirectoryUseCase(NewNodeUseCase(repository.NewNodeRepository(db), tx, nil, nil), registry, nil, nil)
	return &mixedMigrationFixture{ctx: ctx, db: db, src: src, dst: dst, registry: registry, repo: repo, uc: uc,
		dir: dir, principal: principal, taskID: result.Task.ID, totalBytes: totalBytes}
}

func (f *mixedMigrationFixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if err := f.db.Exec(sql, args...).Error; err != nil {
		t.Fatal(err)
	}
}

func (f *mixedMigrationFixture) claim(t *testing.T) domain.TaskItem {
	t.Helper()
	item, ok, err := f.repo.ClaimNextItem(f.ctx)
	if !ok || err != nil || item.TaskID != f.taskID {
		t.Fatalf("claim %+v, ok=%v err=%v", item, ok, err)
	}
	return item
}

func (f *mixedMigrationFixture) readFile(t *testing.T, nodeID uint64) string {
	t.Helper()
	token, err := f.dir.GetFileContentToken(f.ctx, GetFileLinkQuery{
		Actor: f.principal, LibraryID: migrationFixtureLibrary, NodeID: nodeID,
	})
	if err != nil {
		t.Fatal(err)
	}
	content, err := f.dir.OpenDirectoryContent(f.ctx, token, false)
	if err != nil {
		t.Fatal(err)
	}
	defer content.Close()
	b, err := io.ReadAll(content.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMigrationMixedBatchKeepsEveryFileDownloadable(t *testing.T) {
	f := newMixedMigrationFixture(t, 4)
	original := maps.Clone(f.src.objects)
	// 目录外还有一个逻辑文件引用同一物理对象，下载也应随成功项一起切换。
	success := f.claim(t)
	const sharedID = 300
	f.exec(t, "INSERT INTO nodes VALUES (?,NULL,?,1,'shared',NULL)", sharedID, migrationFixtureLibrary)
	f.exec(t, "INSERT INTO node_files VALUES (?,?,?,?, 'application/octet-stream',now())",
		sharedID, migrationFixtureLibrary, success.StorageObjectID, success.FileSize)
	if err := f.uc.processItem(f.ctx, success); err != nil {
		t.Fatal(err)
	}
	failed := f.claim(t)
	f.dst.corrupt = failed.TargetKey
	if err := f.uc.processItem(f.ctx, failed); err == nil {
		t.Fatal("expected size verification failure")
	}
	active := f.claim(t)
	f.dst.blockStat = active.TargetKey
	done := make(chan error, 1)
	go func() { done <- f.uc.processItem(f.ctx, active) }()
	select {
	case <-f.dst.checking:
	case err := <-done:
		t.Fatalf("worker ended before verification: %v", err)
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	if err := f.uc.Cancel(f.ctx, f.principal, f.taskID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}

	task, err := f.repo.GetTask(f.ctx, f.taskID)
	if err != nil || task.Status != domain.TaskStatusCanceled || task.CompletedObjects != 1 ||
		task.FailedObjects != 1 || task.SkippedObjects != 2 ||
		task.TransferredBytes < success.FileSize || task.TransferredBytes >= f.totalBytes {
		t.Fatalf("final task %+v, err=%v", task, err)
	}
	items, err := f.repo.ListItemsByTask(f.ctx, f.taskID)
	if err != nil || len(items) != 4 {
		t.Fatalf("items %+v, err=%v", items, err)
	}
	if _, ok, err := f.repo.ClaimNextItem(f.ctx); ok || err != nil {
		t.Fatalf("claim after cancellation: ok=%v err=%v", ok, err)
	}
	checkFile := func(nodeID uint64, item domain.TaskItem) {
		t.Helper()
		key, provider := item.SourceKey, "src"
		if item.ID == success.ID {
			key, provider = item.TargetKey, "dst"
		}
		view, err := f.dir.nodes.findNodeView(f.ctx, nodeID, migrationFixtureLibrary)
		if err != nil {
			t.Fatal(err)
		}
		if view.StorageKey != key || view.StorageProvider != provider || view.StorageBucket != "test" ||
			view.FileSize != item.FileSize || view.MIMEType != "application/octet-stream" {
			t.Errorf("node %d: wrong file metadata: %+v", nodeID, view)
		}
		if got := f.readFile(t, nodeID); got != original[item.SourceKey] {
			t.Errorf("node %d downloaded %q", nodeID, got)
		}
	}
	for _, item := range items {
		wantStatus := domain.ItemStatusSkipped
		switch item.ID {
		case success.ID:
			wantStatus = domain.ItemStatusDone
		case failed.ID:
			wantStatus = domain.ItemStatusFailed
		}
		if item.Status != wantStatus {
			t.Errorf("item %d: got %q, want %q", item.ID, item.Status, wantStatus)
		}
		if item.ID != success.ID && item.ID != failed.ID && item.ID != active.ID && item.StartedAt != nil {
			t.Error("queued item unexpectedly started")
		}
		checkFile(uint64(item.StorageObjectID+100), item)
	}
	checkFile(sharedID, success)
	expectedTarget := map[string]string{success.TargetKey: original[success.SourceKey]}
	delete(original, success.SourceKey)
	if !maps.Equal(f.src.objects, original) || !maps.Equal(f.dst.objects, expectedTarget) {
		t.Fatalf("unexpected retained objects: source=%v target=%v", f.src.objects, f.dst.objects)
	}
}
