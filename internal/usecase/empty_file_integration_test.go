package usecase

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/config"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/storage"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// 仅使用本机一次性库。独占 schema 让不同连接共享已提交数据，同时避开原有表。
func emptyFilePostgres(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("OMNIFLOW_EMPTY_FILE_TEST_DSN")
	if dsn == "" {
		t.Skip("requires a disposable omniflow_empty_file_test database")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || len(cfg.Fallbacks) != 0 || cfg.Database != "omniflow_empty_file_test" {
		t.Fatal("requires 127.0.0.1/omniflow_empty_file_test with sslmode=disable")
	}
	schema := "empty_file_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	// 刻意提高默认隔离级别，防止等锁前固定的快照漏读刚提交的回执。
	cfg.RuntimeParams["default_transaction_isolation"] = "repeatable read"
	cfg.RuntimeParams["search_path"] = schema
	cfg.RuntimeParams["application_name"] = schema
	pool := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = pool.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(sql string) {
		t.Helper()
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA " + schema)
	t.Cleanup(func() { exec("DROP SCHEMA " + schema + " CASCADE") })
	exec(`CREATE TABLE nodes (id bigserial PRIMARY KEY, library_id bigint, parent_id bigint, node_type smallint,
		name text, ext text, built_in_type text, archive_mode boolean, view_meta jsonb, sort_order int,
		deleted_at timestamptz, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now());
		CREATE TABLE storage_objects (id bigserial PRIMARY KEY, library_id bigint, provider text, bucket text,
		object_key text UNIQUE, version_id text, etag text, checksum_sha256 text, storage_class text, content_length bigint,
		content_type text, extra jsonb, deleted_at timestamptz, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now());
		CREATE TABLE node_files (file_id bigint PRIMARY KEY REFERENCES nodes, library_id bigint, storage_object_id bigint REFERENCES storage_objects,
		mime_type text, file_size bigint, checksum_sha256 text, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now());
		INSERT INTO nodes(id,library_id,node_type,name) VALUES(700,23,0,'folder')`)
	for _, path := range []string{"2026-05-03-node-visible-name-and-storage-provider.sql", "2026-05-07-upload-sessions.sql", "2026-09-22-upload-strict-parent.sql"} {
		ddl, err := os.ReadFile("../../docs/schema/" + path)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(ddl))
	}
	return db
}

type emptyFilePGStore struct {
	storage.ObjectStorage
	mu              sync.Mutex
	objects         map[string]int64
	puts, deletes   []string
	started, resume chan struct{}
}

func (*emptyFilePGStore) Bucket() string { return "test" }

func (s *emptyFilePGStore) StatObject(_ context.Context, key string) (storage.ObjectInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	size, ok := s.objects[key]
	if !ok {
		return storage.ObjectInfo{}, errors.New("missing test object")
	}
	return storage.ObjectInfo{Size: size}, nil
}

func (s *emptyFilePGStore) Upload(ctx context.Context, key string, body io.Reader, size int64, contentType string) error {
	if n, err := io.Copy(io.Discard, body); err != nil || n != 0 || size != 0 || contentType != "text/plain; charset=utf-8" {
		return errors.New("unexpected object")
	}
	s.mu.Lock()
	s.objects[key] = size
	s.puts = append(s.puts, key)
	first := len(s.puts) == 1
	s.mu.Unlock()
	if first && s.started != nil {
		close(s.started)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.resume:
		}
	}
	return nil
}

func (s *emptyFilePGStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, key)
	s.deletes = append(s.deletes, key)
	return nil
}

func emptyFileIntegration(t *testing.T) (*gorm.DB, *UploadSessionUseCase, *emptyFilePGStore, CreateEmptyFileCommand) {
	t.Helper()
	db := emptyFilePostgres(t)
	store := &emptyFilePGStore{objects: make(map[string]int64)}
	reg := storage.NewStorageRegistry()
	_, err := reg.Reload(&config.StorageConfig{DefaultProvider: "fixture", Providers: map[string]config.ProviderConfig{
		"fixture": {Type: "MINIO", Endpoint: "example.invalid", Bucket: "test"},
	}}, func(string, config.ProviderConfig) (storage.ObjectStorage, func(), error) { return store, nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	tx, auth := repository.NewTransactor(db), authz.NewAllowAll()
	nodes := NewNodeUseCase(repository.NewNodeRepository(db), tx, auth, nil, reg)
	uc := NewUploadSessionUseCase(repository.NewUploadSessionRepository(db), tx, nodes, reg, auth, nil, nil)
	cmd := CreateEmptyFileCommand{Actor: actor.Actor{ID: "42", Kind: actor.KindUser}, LibraryID: 23, ParentID: 700,
		ClientOperationID: fmt.Sprintf("ef1-%d-%s", time.Now().UnixMilli(), strings.Repeat("a", 32)), Name: "测试", Ext: "txt", StorageProvider: "fixture"}
	return db, uc, store, cmd
}

// 既校验完整绑定，也排除未绑定的节点、存储记录和未提交会话。
func assertEmptyFileRows(t *testing.T, db *gorm.DB, want int) {
	t.Helper()
	var nodes, files, objects, sessions, bound int
	err := db.Raw(`SELECT (SELECT count(*) FROM nodes WHERE node_type=1),(SELECT count(*) FROM node_files),
		(SELECT count(*) FROM storage_objects),(SELECT count(*) FROM upload_sessions),count(*)
		FROM upload_sessions s JOIN nodes n ON s.completed_node_id=n.id AND s.parent_id=n.parent_id AND s.library_id=n.library_id
		JOIN node_files f ON f.file_id=n.id JOIN storage_objects o ON o.id=f.storage_object_id AND s.storage_key=o.object_key
		WHERE s.status='committed' AND f.file_size=0 AND o.content_length=0 AND s.storage_provider=o.provider`).
		Row().Scan(&nodes, &files, &objects, &sessions, &bound)
	if err != nil || nodes != want || files != want || objects != want || sessions != want || bound != want {
		t.Fatalf("nodes=%d files=%d objects=%d sessions=%d bound=%d want=%d err=%v", nodes, files, objects, sessions, bound, want, err)
	}
}

func TestEmptyFileIntegrationConcurrency(t *testing.T) {
	db, uc, store, cmd := emptyFileIntegration(t)
	store.started, store.resume = make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	type reply struct {
		result EmptyFileResult
		err    error
	}
	send := func(fn func(context.Context, CreateEmptyFileCommand) (EmptyFileResult, error)) <-chan reply {
		done := make(chan reply, 1)
		wg.Go(func() { r, err := fn(ctx, cmd); done <- reply{r, err} })
		return done
	}
	owner := send(uc.CreateEmptyFile)
	select {
	case <-store.started:
	case r := <-owner:
		t.Fatalf("unexpected early return: %v", r.err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	replay, lookup := send(uc.CreateEmptyFile), send(uc.ReconcileEmptyFile)
	// 确认两个后到请求均在 PostgreSQL 中等待同一事务，无需按机器速度猜测请求顺序。
	for {
		var waiting int
		err := db.WithContext(ctx).Raw(`SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a USING(pid)
			WHERE l.locktype='advisory' AND NOT l.granted AND a.application_name=current_schema()`).Scan(&waiting).Error
		if err != nil {
			t.Fatal(err)
		}
		if waiting == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	assertEmptyFileRows(t, db, 0)
	other := cmd
	other.Actor.ID = "43"
	if r, err := uc.ReconcileEmptyFile(ctx, other); err != nil || r.State != "uncommitted" {
		t.Fatalf("other actor: %s, %v", r.State, err)
	}
	other = cmd
	other.Name += "2"
	other.ClientOperationID = cmd.ClientOperationID[:len(cmd.ClientOperationID)-1] + "b"
	if r, err := uc.CreateEmptyFile(ctx, other); err != nil || r.State != "committed" {
		t.Fatalf("other name: %s, %v", r.State, err)
	}
	assertEmptyFileRows(t, db, 1)
	close(store.resume)
	var id uint64
	for i, ch := range []<-chan reply{owner, replay, lookup} {
		r := <-ch
		if r.err != nil || r.result.State != "committed" || r.result.Node == nil || r.result.Replayed != (i != 0) {
			t.Fatalf("reply %d: %+v, %v", i, r.result, r.err)
		}
		if i > 0 && r.result.Node.ID != id {
			t.Fatal("receipt switched nodes")
		}
		id = r.result.Node.ID
	}
	assertEmptyFileRows(t, db, 2)
	if len(store.puts) != 2 || len(store.deletes) != 0 {
		t.Fatal("duplicate object side effects")
	}
}

func TestEmptyFileIntegrationConflict(t *testing.T) {
	db, uc, store, cmd := emptyFileIntegration(t)
	store.started, store.resume = make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	done := make(chan error, 1)
	wg.Go(func() { _, err := uc.CreateEmptyFile(ctx, cmd); done <- err })
	select {
	case <-store.started:
	case err := <-done:
		t.Fatalf("unexpected early return: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	other := cmd
	other.ClientOperationID = cmd.ClientOperationID[:len(cmd.ClientOperationID)-1] + "b"
	winner, err := uc.CreateEmptyFile(ctx, other)
	if err != nil || winner.Node == nil {
		t.Fatalf("other operation: %v", err)
	}
	close(store.resume)
	if err := <-done; !errors.Is(err, ErrNodeNameConflict) {
		t.Fatalf("expected name conflict, got %v", err)
	}
	assertEmptyFileRows(t, db, 1)
	if len(store.puts) != 2 || len(store.deletes) != 1 || store.deletes[0] != store.puts[0] || store.deletes[0] == winner.Node.StorageKey {
		t.Fatal("cleanup must only delete the losing upload")
	}
}

type emptyFileLostResponse struct{ repository.Transactor }

func (tx emptyFileLostResponse) WithinTx(ctx context.Context, fn func(context.Context) error) error {
	if err := tx.Transactor.WithinTx(ctx, fn); err != nil {
		return err
	}
	return errors.New("response lost after commit")
}

func TestEmptyFileIntegrationReceipt(t *testing.T) {
	db, uc, store, cmd := emptyFileIntegration(t)
	ctx := t.Context()
	tx := uc.tx
	uc.tx = emptyFileLostResponse{tx}
	if r, err := uc.CreateEmptyFile(ctx, cmd); err == nil || r.Node != nil {
		t.Fatal("commit was not acknowledged")
	}
	uc.tx = tx
	assertEmptyFileRows(t, db, 1)
	store.objects[store.puts[0]] = 123
	if err := db.Exec("UPDATE node_files SET file_size=123; UPDATE storage_objects SET content_length=123").Error; err != nil {
		t.Fatal(err)
	}
	r, err := uc.ReconcileEmptyFile(ctx, cmd)
	if err != nil || r.Node == nil || r.State != "committed" || r.Node.FileSize != 0 {
		t.Fatalf("missing original snapshot: %+v, %v", r, err)
	}
	again, err := uc.CreateEmptyFile(ctx, cmd)
	if err != nil || !again.Replayed || again.Node == nil || again.Node.ID != r.Node.ID {
		t.Fatalf("bad replay: %+v, %v", again, err)
	}
	cmd.Name += "2"
	if _, err := uc.CreateEmptyFile(ctx, cmd); !errors.Is(err, ErrConflict) {
		t.Fatalf("mismatched retry: %v", err)
	}
	if _, err := uc.ReconcileEmptyFile(ctx, cmd); !errors.Is(err, ErrConflict) {
		t.Fatalf("mismatched lookup: %v", err)
	}
	var size int
	if err := db.Raw("SELECT file_size FROM node_files WHERE file_id=?", r.Node.ID).Scan(&size).Error; err != nil ||
		size != 123 || store.objects[r.Node.StorageKey] != 123 || len(store.puts) != 1 || len(store.deletes) != 0 {
		t.Fatalf("subsequent content changed: size=%d, err=%v", size, err)
	}
}

// 同一用户在普通上传中主动使用空文件内部操作号，两种用途仍应独立认领、独立查回。
func TestEmptyFileIntegrationOrdinaryUpload(t *testing.T) {
	_, uc, store, cmd := emptyFileIntegration(t)
	ctx := t.Context()
	ordinary, err := uc.Init(ctx, InitUploadSessionCommand{
		Actor: cmd.Actor, LibraryID: cmd.LibraryID, ParentID: cmd.ParentID,
		StorageProvider: cmd.StorageProvider, FileName: "ordinary.txt", FileSize: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	store.objects[ordinary.StorageKey] = 4
	op := "internal:empty:" + cmd.ClientOperationID
	complete := CompleteUploadSessionCommand{Actor: cmd.Actor, UploadID: ordinary.UploadID, ClientOperationID: op}
	node, err := uc.Complete(ctx, complete)
	if err != nil || node.FileSize != 4 {
		t.Fatalf("ordinary upload: %+v, %v", node, err)
	}
	if r, err := uc.ReconcileEmptyFile(ctx, cmd); err != nil || r.State != "uncommitted" || r.Node != nil {
		t.Fatalf("ordinary receipt leaked: %+v, %v", r, err)
	}
	created, err := uc.CreateEmptyFile(ctx, cmd)
	if err != nil || created.Node == nil || created.Node.ID == node.ID {
		t.Fatalf("empty file: %+v, %v", created, err)
	}
	if r, err := uc.ReconcileEmptyFile(ctx, cmd); err != nil || r.Node == nil || r.Node.ID != created.Node.ID {
		t.Fatalf("empty file receipt: %+v, %v", r, err)
	}
	if r, err := uc.ReconcileCompletion(ctx, cmd.Actor, op); err != nil || r.Node == nil || r.Node.ID != node.ID {
		t.Fatalf("ordinary receipt: %+v, %v", r, err)
	}
	session, err := uc.repo.GetByOperationIDAndActor(ctx, "user:42", op)
	if err != nil || session.CompletedNodeID != created.Node.ID {
		t.Fatalf("empty file session: %v", err)
	}
	complete.UploadID = session.ID
	if _, err := uc.Complete(ctx, complete); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ordinary completion must reject an empty file session: %v", err)
	}
}

func TestEmptyFileIntegrationRollback(t *testing.T) {
	db, uc, store, cmd := emptyFileIntegration(t)
	ctx := t.Context()
	cmd.DryRun = true
	r, err := uc.CreateEmptyFile(ctx, cmd)
	if err != nil || r.Node != nil || r.State != "validated" || len(store.puts)+len(store.deletes) != 0 {
		t.Fatalf("dry run: %+v, %v", r, err)
	}
	assertEmptyFileRows(t, db, 0)
	cmd.DryRun = false
	if err := db.Exec("ALTER TABLE upload_sessions ADD CONSTRAINT fail_receipt CHECK (status='pending')").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := uc.CreateEmptyFile(ctx, cmd); err == nil {
		t.Fatal("expected a rejected receipt update")
	}
	assertEmptyFileRows(t, db, 0)
	if len(store.puts) != 1 || len(store.deletes) != 1 || store.puts[0] != store.deletes[0] {
		t.Fatal("failed receipt leaked object")
	}
	if r, err := uc.ReconcileEmptyFile(ctx, cmd); err != nil || r.State != "uncommitted" {
		t.Fatalf("rollback status: %s, %v", r.State, err)
	}
	if err := db.Exec("ALTER TABLE upload_sessions DROP CONSTRAINT fail_receipt").Error; err != nil {
		t.Fatal(err)
	}
	if r, err := uc.CreateEmptyFile(ctx, cmd); err != nil || r.Node == nil || r.Node.StorageKey == store.puts[0] {
		t.Fatalf("retry: %+v, %v", r, err)
	}
	assertEmptyFileRows(t, db, 1)
}
