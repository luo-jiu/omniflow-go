package usecase

import (
	"errors"
	"io"
	"strings"
	"testing"

	"omniflow-go/internal/repository"
	migrationpg "omniflow-go/internal/repository/postgres/impl/migration"
)

// 首次读取正文时触发另一项操作，固定两次提交的先后顺序。
type interleavedMigrationEdit struct {
	io.Reader
	beforeRead func()
}

func (r *interleavedMigrationEdit) Read(b []byte) (int, error) {
	if r.beforeRead != nil {
		r.beforeRead()
		r.beforeRead = nil
	}
	return r.Reader.Read(b)
}

func TestMigrationAndFileEditKeepNewerBinding(t *testing.T) {
	const nodeID = 201
	const edited = "new edited content"
	t.Run("migration finishes during edit upload", func(t *testing.T) {
		f := newMixedMigrationFixture(t, 1)
		f.exec(t, "ALTER TABLE nodes ADD COLUMN updated_at timestamptz")
		item := f.claim(t)
		srcContent := f.src.objects[item.SourceKey]
		edit := &interleavedMigrationEdit{Reader: strings.NewReader(edited), beforeRead: func() {
			if err := f.uc.processItem(f.ctx, item); err != nil {
				t.Fatal(err)
			}
		}}
		_, err := f.dir.UpdateFileContent(f.ctx, UpdateFileContentCommand{
			Actor: f.principal, LibraryID: migrationFixtureLibrary, NodeID: nodeID,
			Content: edit, FileSize: int64(len(edited)),
		})
		if !errors.Is(err, repository.ErrConflict) || len(f.src.objects) != 0 {
			t.Fatalf("stale edit: err=%v, remaining source objects=%v", err, f.src.objects)
		}
		if got := f.readFile(t, nodeID); got != srcContent {
			t.Fatalf("download after stale edit = %q, want %q", got, srcContent)
		}
	})

	t.Run("edit commits before migration swaps references", func(t *testing.T) {
		f := newMixedMigrationFixture(t, 1)
		f.exec(t, "ALTER TABLE nodes ADD COLUMN updated_at timestamptz")
		item := f.claim(t)
		// 已上传并校验目标后，用户在相同对象 ID 上成功保存新的正文。
		target := f.src.objects[item.SourceKey]
		if err := f.dst.Upload(f.ctx, item.TargetKey, strings.NewReader(target), item.FileSize, "text/plain"); err != nil {
			t.Fatal(err)
		}
		_, err := f.dir.UpdateFileContent(f.ctx, UpdateFileContentCommand{
			Actor: f.principal, LibraryID: migrationFixtureLibrary, NodeID: nodeID,
			Content: strings.NewReader(edited), FileSize: int64(len(edited)),
		})
		if err != nil {
			t.Fatal(err)
		}
		tx := f.db.Begin()
		_, err = f.repo.WithTx(tx).SwapStorageObject(f.ctx, migrationpg.SwapInput{
			OldStorageObjectID: item.StorageObjectID, LibraryID: migrationFixtureLibrary,
			SourceProvider: item.SourceProvider, SourceBucket: item.SourceBucket, SourceKey: item.SourceKey,
			TargetProvider: "dst", TargetBucket: "test", TargetKey: item.TargetKey, ContentLength: item.FileSize,
		})
		tx.Rollback()
		if !errors.Is(err, migrationpg.ErrConflict) {
			t.Fatalf("stale swap: %v", err)
		}
		if got := f.readFile(t, nodeID); got != edited {
			t.Fatalf("download after stale swap = %q", got)
		}
	})

	t.Run("foreign reference protects source", func(t *testing.T) {
		f := newMixedMigrationFixture(t, 1)
		item := f.claim(t)
		f.exec(t, "INSERT INTO node_files (file_id, library_id, storage_object_id) VALUES (987, 55, ?)", item.StorageObjectID)
		original := f.src.objects[item.SourceKey]
		if err := f.uc.processItem(f.ctx, item); !errors.Is(err, migrationpg.ErrConflict) {
			t.Fatalf("foreign reference should prevent migration: %v", err)
		}
		if len(f.dst.objects) != 0 || f.src.objects[item.SourceKey] != original || f.readFile(t, nodeID) != original {
			t.Fatal("foreign reference migration altered the source")
		}
	})
}
