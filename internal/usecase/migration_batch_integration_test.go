package usecase

import (
	"errors"
	"testing"

	domain "omniflow-go/internal/domain/migration"
)

func TestEnqueueMigrationBatchDeduplicatesAcrossAllRoots(t *testing.T) {
	f := newMixedMigrationFixture(t, 3)
	if err := f.uc.Cancel(f.ctx, f.principal, f.taskID); err != nil {
		t.Fatal(err)
	}
	// 独立的文件、目录中的旧引用和位于目录外的另一个文件共用对象 101。
	f.exec(t, "INSERT INTO nodes VALUES (301,NULL,?,1,'shared',NULL),(302,NULL,?,0,'empty',NULL)",
		migrationFixtureLibrary, migrationFixtureLibrary)
	f.exec(t, "INSERT INTO node_files SELECT 301,library_id,storage_object_id,file_size,mime_type,updated_at FROM node_files WHERE file_id=201")
	f.exec(t, "UPDATE storage_objects SET provider='dst' WHERE id=103")
	f.exec(t, "INSERT INTO nodes VALUES (303,20,?,0,'nested',NULL),(304,303,?,0,'selected nested folder',NULL)",
		migrationFixtureLibrary, migrationFixtureLibrary)
	f.exec(t, "UPDATE nodes SET parent_id=304 WHERE id=202")

	cmd := EnqueueMigrationBatchCommand{
		Actor: f.principal, LibraryID: migrationFixtureLibrary,
		RootNodeIDs: []int64{301, 201, 203, 302, migrationFixtureFolder, 304, 202, 301}, TargetProvider: "DST",
	}
	countTasks := func() int64 {
		t.Helper()
		var n int64
		if err := f.db.Table("migration_tasks").Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := countTasks()
	expectedBytes := int64(len(f.src.objects["original-101.bin"]) + len(f.src.objects["original-102.bin"]))
	cmd.DryRun = true
	preview, err := f.uc.EnqueueBatch(f.ctx, cmd)
	if err != nil || len(preview.Tasks) != 0 || preview.PlannedObjects != 2 || preview.PlannedBytes != expectedBytes || countTasks() != before {
		t.Fatalf("preview %+v, err=%v", preview, err)
	}

	for _, dryRun := range []bool{false, true} {
		invalid := cmd
		invalid.DryRun = dryRun
		invalid.RootNodeIDs = []int64{201, 999}
		if _, err := f.uc.EnqueueBatch(f.ctx, invalid); !errors.Is(err, ErrNotFound) || countTasks() != before {
			t.Fatalf("missing root, dryRun=%v: %v", dryRun, err)
		}
	}
	// 让第二个任务插入失败，验证前一个任务及其子项都随同回滚。
	f.exec(t, "ALTER TABLE migration_tasks ADD CONSTRAINT fail_second CHECK (root_node_id <> 20) NOT VALID")
	cmd.DryRun = false
	if _, err := f.uc.EnqueueBatch(f.ctx, cmd); err == nil || countTasks() != before {
		t.Fatalf("partial batch persisted, err=%v", err)
	}
	f.exec(t, "ALTER TABLE migration_tasks DROP CONSTRAINT fail_second")
	result, err := f.uc.EnqueueBatch(f.ctx, cmd)
	if err != nil || len(result.Tasks) != 2 || result.PlannedObjects != 2 || result.PlannedBytes != expectedBytes || countTasks() != before+2 {
		t.Fatalf("execute %+v, err=%v", result, err)
	}
	for i, root := range []int64{301, migrationFixtureFolder} {
		task := result.Tasks[i]
		items, err := f.repo.ListItemsByTask(f.ctx, task.ID)
		if err != nil || task.RootNodeID != root || len(items) != 1 || items[0].StorageObjectID != int64(101+i) {
			t.Fatalf("root %d, task=%+v items=%+v, err=%v", root, task, items, err)
		}
	}

	cmd.RootNodeIDs = []int64{203, 302}
	empty, err := f.uc.EnqueueBatch(f.ctx, cmd)
	if err != nil || empty.Tasks == nil || len(empty.Tasks) != 0 || empty.PlannedObjects != 0 || countTasks() != before+2 {
		t.Fatalf("empty selection %+v, err=%v", empty, err)
	}

	original := f.src.objects["original-101.bin"]
	for range result.Tasks {
		item, ok, err := f.repo.ClaimNextItem(f.ctx)
		if err != nil || !ok {
			t.Fatalf("claim shared batch: ok=%v, err=%v", ok, err)
		}
		if err := f.uc.processItem(f.ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	for _, task := range result.Tasks {
		finished, err := f.repo.GetTask(f.ctx, task.ID)
		if err != nil || finished.Status != domain.TaskStatusCompleted || finished.CompletedObjects != 1 {
			t.Fatalf("finished task %+v, err=%v", finished, err)
		}
	}
	if len(f.dst.objects) != 2 || f.readFile(t, 201) != original || f.readFile(t, 301) != original {
		t.Fatal("shared files did not retain access to the migrated content")
	}
}
