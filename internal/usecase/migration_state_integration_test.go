package usecase

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/config"
	migration "omniflow-go/internal/domain/migration"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/storage"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// 不同连接必须能观察对方提交。给所有连接指定独占的 schema，避免访问业务表。
func migrationStateDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("OMNIFLOW_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("OMNIFLOW_TEST_POSTGRES_DSN is not set")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "migration_state_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	cfg.RuntimeParams["search_path"] = schema
	pool := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = pool.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Error(err)
		}
	})
	ddl, err := os.ReadFile("../../docs/schema/2026-05-09-migration-tasks.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(ddl)).Error; err != nil {
		t.Fatal(err)
	}
	return db
}

type blockedMigrationStore struct {
	copyTestStore
	uploadStarted chan struct{}
	discarded     atomic.Int32
}

func (s *blockedMigrationStore) Delete(context.Context, string) error {
	s.discarded.Add(1)
	return nil
}

func (s *blockedMigrationStore) Upload(ctx context.Context, _ string, _ io.Reader, _ int64, _ string) error {
	s.uploadStarted <- struct{}{}
	<-ctx.Done()
	return ctx.Err()
}

func TestMigrationClaimAndCancellation(t *testing.T) {
	db := migrationStateDB(t)
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	repo := repository.NewMigrationRepository(db)
	store := &blockedMigrationStore{uploadStarted: make(chan struct{}, 2)}
	registry := storage.NewStorageRegistry()
	provider := config.ProviderConfig{Type: "MINIO", Endpoint: "localhost:9000", Bucket: "test"}
	_, err := registry.Reload(&config.StorageConfig{DefaultProvider: "src",
		Providers: map[string]config.ProviderConfig{"src": provider, "dst": provider}},
		func(string, config.ProviderConfig) (storage.ObjectStorage, func(), error) { return store, nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	uc := NewMigrationUseCase(repo, registry, nil, nil, repository.NewTransactor(db), nil)
	seed := func(id string, n int) {
		t.Helper()
		if err := db.Exec(`INSERT INTO migration_tasks (id,actor_id,library_id,root_node_id,target_provider,status,total_objects)
			VALUES (?, 'actor', 43, 20, 'dst', 'pending', ?)`, id, n).Error; err != nil {
			t.Fatal(err)
		}
		for i := range n {
			if err := db.Exec(`INSERT INTO migration_task_items (task_id,storage_object_id,source_provider,source_bucket,
				source_key,target_key,file_size,status) VALUES (?, ?, 'src','test','key','newkey',5,'pending')`, id, i+1).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	claim := func() migration.TaskItem {
		t.Helper()
		item, ok, err := repo.ClaimNextItem(ctx)
		if err != nil || !ok || item.Status != migration.ItemStatusRunning {
			t.Fatalf("claim: %+v, ok=%v err=%v", item, ok, err)
		}
		return item
	}
	seed("cancel", 3)
	first := claim()
	running, err := repo.GetTask(ctx, first.TaskID)
	if err != nil || running.Status != migration.TaskStatusRunning || running.StartedAt == nil {
		t.Fatalf("claimed parent: %+v, err=%v", running, err)
	}
	second := claim()
	after, err := repo.GetTask(ctx, first.TaskID)
	if err != nil || after.StartedAt == nil || !after.StartedAt.Equal(*running.StartedAt) {
		t.Fatalf("second claim changed start: %+v, err=%v", after, err)
	}
	done := make(chan error, 2)
	for _, item := range []migration.TaskItem{first, second} {
		go func() { done <- uc.processItem(ctx, item) }()
		select {
		case <-store.uploadStarted:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	principal := actor.Actor{ID: "actor"}
	if err := uc.Cancel(ctx, principal, "cancel"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("cancel did not stop active uploads")
		}
	}
	if got := store.discarded.Load(); got != 2 {
		t.Fatalf("expected cleanup of both interrupted uploads, got %d", got)
	}
	canceled, err := repo.GetTask(ctx, first.TaskID)
	if err != nil || canceled.Status != migration.TaskStatusCanceled || canceled.SkippedObjects != 3 || canceled.FailedObjects != 0 {
		t.Fatalf("canceled task: %+v, err=%v", canceled, err)
	}
	if canceled.ErrorMessage != "" {
		t.Fatalf("user cancellation was recorded as a task error: %q", canceled.ErrorMessage)
	}
	items, err := repo.ListItemsByTask(ctx, first.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Status != migration.ItemStatusSkipped {
			t.Fatalf("late item update: %+v", item)
		}
	}
	if _, changed, err := repo.AggregateTaskProgressIfFinal(ctx, first.TaskID); err != nil || changed {
		t.Fatalf("late aggregation after cancel: changed=%v err=%v", changed, err)
	}

	// 最后一项已取得切换锁。取消与收尾使用不同连接，提交后取消必须返回冲突。
	seed("finish", 1)
	last := claim()
	tx := db.WithContext(ctx).Begin()
	defer tx.Rollback()
	locked := repo.WithTx(tx)
	if active, err := locked.LockActiveTask(ctx, last.TaskID); err != nil || !active {
		t.Fatalf("lock before swap: active=%v err=%v", active, err)
	}
	go func() { done <- uc.Cancel(ctx, principal, last.TaskID) }()
	if err := locked.MarkItemDone(ctx, last.ID, 12); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := locked.AggregateTaskProgressIfFinal(ctx, last.TaskID); err != nil || !changed {
		t.Fatalf("final aggregation: changed=%v err=%v", changed, err)
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrConflict) {
		t.Fatalf("late cancel: %v", err)
	}

	// worker 传输时限到达，也能写入失败终态。
	seed("timeout", 1)
	timedOut := claim()
	expired, expire := context.WithCancel(ctx)
	expire()
	cause := fmt.Errorf("transfer: %w", context.DeadlineExceeded)
	_ = uc.failItem(expired, timedOut, cause)
	failed, err := repo.GetTask(ctx, timedOut.TaskID)
	if err != nil || failed.Status != migration.TaskStatusFailed || failed.FailedObjects != 1 {
		t.Fatalf("expired transfer: %+v, err=%v", failed, err)
	}
}
