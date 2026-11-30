package usecase

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/repository"
)

func newLibraryTagTest(t *testing.T) (*TagUseCase, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	return NewTagUseCase(repository.NewTagRepository(gdb), repository.NewTransactor(gdb), authz.NewAllowAll()), mock
}

func libraryTagRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "library_id", "name", "dimension", "color", "enabled", "scope"})
}

func TestLibraryTagPagingAndCursorScope(t *testing.T) {
	u, mock := newLibraryTagTest(t)
	mock.ExpectQuery(`SELECT .* FROM "tags" .*LIMIT`).WillReturnRows(libraryTagRows().AddRow(10, 3, "自然", "风格", "#123456", true, "resource").AddRow(20, 3, "音乐", "风格", "#123456", true, "resource"))
	mock.ExpectQuery(`SELECT .* FROM "tags" .*library_id IS NULL.*EXISTS`).WillReturnRows(libraryTagRows())
	input := LibraryTagsQuery{LibraryID: 3, Keyword: "自", Limit: 1}
	page, err := u.ListLibraryTags(context.Background(), input)
	if err != nil || len(page.Entries) != 1 || !page.HasMore || page.NextCursor == "" {
		t.Fatalf("%+v %v", page, err)
	}
	input.Cursor = page.NextCursor
	input.Keyword = "音乐"
	if _, err := u.ListLibraryTags(context.Background(), input); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("cursor accepted changed query: %v", err)
	}
	input.Keyword = "自"
	mock.ExpectQuery(`SELECT .* FROM "tags" .*id > .*LIMIT`).WillReturnRows(libraryTagRows().AddRow(20, 3, "自然音", "风格", "#123456", true, "resource"))
	mock.ExpectQuery(`SELECT .* FROM "tags" .*library_id IS NULL.*EXISTS`).WillReturnRows(libraryTagRows())
	page, err = u.ListLibraryTags(context.Background(), input)
	if err != nil || page.HasMore || len(page.Entries) != 1 || page.Entries[0].ID != 20 {
		t.Fatalf("%+v %v", page, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLibraryTagAuthorizationPrecedesDataAccess(t *testing.T) {
	u, mock := newLibraryTagTest(t)
	u.authorizer = tagDeltaDenyAuthorizer{}
	principal := actor.Actor{ID: "7", Kind: actor.KindUser}
	_, readErr := u.ListLibraryTags(context.Background(), LibraryTagsQuery{Actor: principal, LibraryID: 3})
	_, createErr := u.CreateLibraryTag(context.Background(), LibraryTagCreateCommand{Actor: principal, LibraryID: 3, Name: "test"})
	_, updateErr := u.UpdateLibraryTag(context.Background(), LibraryTagUpdateCommand{Actor: principal, LibraryID: 3, TagID: 1})
	deleteErr := u.DeleteLibraryTag(context.Background(), LibraryTagDeleteCommand{Actor: principal, LibraryID: 3, TagID: 1})
	_, badgeErr := u.ListFileLabelBadges(context.Background(), principal, 3, []uint64{9})
	for _, err := range []error{readErr, createErr, updateErr, deleteErr, badgeErr} {
		if !errors.Is(err, authz.ErrPermissionDenied) {
			t.Fatalf("permission bypass: %v", err)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLibraryFileLabelPresetReuseAndDeletion(t *testing.T) {
	u, mock := newLibraryTagTest(t)
	presetRows := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "library_id", "name", "usage", "preset_key"}).
			AddRow(11, 3, "我的红色", "file_label", "red")
	}
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT .* FROM "tags" .*"preset_key"`).
		WithArgs(int64(3), "red", 1).
		WillReturnRows(presetRows())
	mock.ExpectCommit()
	principal := actor.Actor{ID: "7", Kind: actor.KindUser}
	tag, err := u.CreateLibraryTag(context.Background(), LibraryTagCreateCommand{
		Actor: principal, LibraryID: 3, Name: "红色", Usage: "file_label", PresetKey: "red",
	})
	if err != nil || tag.ID != 11 || tag.Name != "我的红色" || tag.PresetKey == nil || *tag.PresetKey != "red" {
		t.Fatalf("preset reuse: %+v, %v", tag, err)
	}
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT .* FROM "tags" .*FOR UPDATE`).WillReturnRows(presetRows())
	mock.ExpectRollback()
	if err := u.DeleteLibraryTag(context.Background(), LibraryTagDeleteCommand{
		Actor: principal, LibraryID: 3, TagID: 11,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("preset deletion: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLibraryFileLabelPresetRejectsRenameAndRecolor(t *testing.T) {
	newName := "新的名称"
	newColor := "#123456"
	for _, test := range []struct {
		name    string
		command LibraryTagUpdateCommand
	}{
		{name: "rename", command: LibraryTagUpdateCommand{Name: &newName}},
		{name: "recolor dry run", command: LibraryTagUpdateCommand{Color: &newColor, DryRun: true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			u, mock := newLibraryTagTest(t)
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT .* FROM "tags" .*FOR UPDATE`).WillReturnRows(
				sqlmock.NewRows([]string{"id", "library_id", "name", "color", "usage", "preset_key"}).
					AddRow(11, 3, "红色", "#DE413B", "file_label", "red"),
			)
			mock.ExpectRollback()

			command := test.command
			command.LibraryID, command.TagID = 3, 11
			if _, err := u.UpdateLibraryTag(context.Background(), command); !errors.Is(err, ErrConflict) {
				t.Fatalf("preset update: %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLibraryFileLabelPresetCanBeDisabled(t *testing.T) {
	u, mock := newLibraryTagTest(t)
	presetRows := func(enabled bool) *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "library_id", "name", "color", "usage", "preset_key", "enabled"}).
			AddRow(11, 3, "红色", "#DE413B", "file_label", "red", enabled)
	}
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT .* FROM "tags" .*FOR UPDATE`).WillReturnRows(presetRows(true))
	mock.ExpectExec(`UPDATE "tags" SET "enabled"=\$1,"updated_at"=\$2 WHERE`).
		WithArgs(false, sqlmock.AnyArg(), uint64(11), uint64(3), "resource").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT .* FROM "tags"`).WillReturnRows(presetRows(false))
	mock.ExpectCommit()

	disabled := 0
	result, err := u.UpdateLibraryTag(context.Background(), LibraryTagUpdateCommand{LibraryID: 3, TagID: 11, Enabled: &disabled})
	if err != nil || result.Enabled != 0 || result.Name != "红色" || result.Color != "#DE413B" {
		t.Fatalf("preset disable: %+v, %v", result, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLibraryFileLabelBadgesAreGroupedAndOrderedByRecentBinding(t *testing.T) {
	u, mock := newLibraryTagTest(t)
	mock.ExpectQuery(`SELECT .* FROM "node_tag_rel" INNER JOIN "tags" .* INNER JOIN "nodes" .*`+
		`"tags"\."usage" = .*"tags"\."deleted_at" IS NULL.*"nodes"\."deleted_at" IS NULL `+
		`ORDER BY "node_tag_rel"\."node_id", ?"node_tag_rel"\."created_at" DESC, ?"node_tag_rel"\."id" DESC$`).
		WithArgs(int64(3), int64(9), int64(10), "file_label").
		WillReturnRows(sqlmock.NewRows([]string{"node_id", "id", "name", "color", "enabled", "preset_key"}).
			AddRow(9, 16, "留给家人", "#123456", false, nil).
			AddRow(9, 15, "红", "#ff1111", true, "red").
			AddRow(10, 15, "红", "#ff1111", true, "red"))
	result, err := u.ListFileLabelBadges(context.Background(), actor.Actor{}, 3, []uint64{9, 10, 9})
	if err != nil || len(result.Entries) != 2 ||
		result.Entries[0].NodeID != 9 || len(result.Entries[0].Tags) != 2 ||
		result.Entries[0].Tags[0].ID != 16 || result.Entries[0].Tags[0].Enabled != 0 ||
		result.Entries[0].Tags[1].ID != 15 || result.Entries[1].NodeID != 10 {
		t.Fatalf("badges: %+v, %v", result, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLibraryTagCreateTransactions(t *testing.T) {
	for _, scenario := range []string{"execute", "dry-run", "conflict", "commit-unknown"} {
		t.Run(scenario, func(t *testing.T) {
			u, mock := newLibraryTagTest(t)
			mock.ExpectBegin()
			insert := mock.ExpectQuery(`INSERT INTO "tags" .*RETURNING "id"`)
			if scenario == "conflict" {
				insert.WillReturnError(errors.New("duplicate key value violates unique constraint"))
			} else {
				insert.WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(25))
				mock.ExpectQuery(`SELECT .* FROM "tags" .*library_id`).WillReturnRows(libraryTagRows().AddRow(25, 3, "中文名称", "自定义分类", "#4F8CFF", false, "resource"))
			}
			switch scenario {
			case "execute":
				mock.ExpectCommit()
			case "commit-unknown":
				mock.ExpectCommit().WillReturnError(errors.New("connection lost"))
			default:
				mock.ExpectRollback()
			}
			zero := 0
			result, err := u.CreateLibraryTag(context.Background(), LibraryTagCreateCommand{Actor: actor.Actor{ID: "7", Kind: actor.KindUser}, LibraryID: 3, Name: "中文名称", Dimension: "自定义分类", Enabled: &zero, DryRun: scenario == "dry-run"})
			if scenario == "conflict" {
				if !errors.Is(err, ErrConflict) {
					t.Fatalf("%v", err)
				}
			} else if scenario == "commit-unknown" {
				if err == nil {
					t.Fatal("unknown commit reported success")
				}
			} else if err != nil || result.ID != 25 || result.Enabled != 0 || result.LibraryID == nil || *result.LibraryID != 3 {
				t.Fatalf("%+v %v", result, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLibraryTagPartialUpdatePreservesOmittedFields(t *testing.T) {
	for _, dry := range []bool{false, true} {
		u, mock := newLibraryTagTest(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT .* FROM "tags" .*FOR UPDATE`).WillReturnRows(libraryTagRows().AddRow(25, 3, "旧名称", "语言", "#123456", false, "resource"))
		// SQL 仅包含 name/updated_at；省略 enabled/color/dimension 不会覆盖它们。
		mock.ExpectExec(`UPDATE "tags" SET "name"=\$1,"updated_at"=\$2 WHERE`).WithArgs("新名称", sqlmock.AnyArg(), uint64(25), uint64(3), "resource").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT .* FROM "tags"`).WillReturnRows(libraryTagRows().AddRow(25, 3, "新名称", "语言", "#123456", false, "resource"))
		if dry {
			mock.ExpectRollback()
		} else {
			mock.ExpectCommit()
		}
		name := "新名称"
		result, err := u.UpdateLibraryTag(context.Background(), LibraryTagUpdateCommand{LibraryID: 3, TagID: 25, Name: &name, DryRun: dry})
		if err != nil || result.Color != "#123456" || result.Dimension != "语言" || result.Enabled != 0 {
			t.Fatalf("%+v %v", result, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLibraryTagWrongLibraryAndDeletedNode(t *testing.T) {
	u, mock := newLibraryTagTest(t)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT .* FROM "tags" .*library_id.*FOR UPDATE`).WithArgs(uint64(25), uint64(4), "resource", 1).WillReturnRows(libraryTagRows())
	mock.ExpectRollback()
	if _, err := u.UpdateLibraryTag(context.Background(), LibraryTagUpdateCommand{LibraryID: 4, TagID: 25}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-library update: %v", err)
	}
	mock.ExpectQuery(`SELECT "id" FROM "nodes" .*library_id`).WithArgs(uint64(9), uint64(3), 1).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	if _, err := u.ListLibraryTags(context.Background(), LibraryTagsQuery{LibraryID: 3, NodeID: 9}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing node: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLibraryTagInputBoundsAndUnicode(t *testing.T) {
	if _, err := normalizeLibraryTagName(strings.Repeat("字", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeLibraryTagName(strings.Repeat("字", 65)); err == nil {
		t.Fatal("oversized name accepted")
	}
	if value, err := normalizeLibraryTagDimension("  同人作品  "); err != nil || value != "同人作品" {
		t.Fatalf("%q %v", value, err)
	}
	empty := ""
	patch, err := libraryTagPatch(LibraryTagUpdateCommand{Description: &empty})
	if err != nil || patch.Description == nil || *patch.Description != nil || patch.Name != nil {
		t.Fatalf("clear/omit collapsed: %+v %v", patch, err)
	}
	for _, q := range []LibraryTagsQuery{{LibraryID: 0}, {LibraryID: 3, IDs: []uint64{0}}, {LibraryID: 3, IDs: make([]uint64, 101)}} {
		if _, err := normalizeLibraryTagFilter(q); err == nil {
			t.Fatalf("accepted %+v", q)
		}
	}
}

func TestLibraryTagLegacyAndDeletedRecallUsesAuthorizedLibrary(t *testing.T) {
	u, mock := newLibraryTagTest(t)
	mock.ExpectQuery(`SELECT "id" FROM "nodes"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9))
	mock.ExpectQuery(`SELECT .* FROM "tags"`).WillReturnRows(libraryTagRows().AddRow(30, 3, "新库标签", "custom", "#123456", true, "resource"))
	mock.ExpectQuery(`SELECT .* FROM "tags" .*library_id IS NULL.*EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"id", "library_id", "name", "dimension", "enabled", "deleted_at"}).AddRow(10, nil, "旧绑定", "custom", false, time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)))
	page, err := u.ListLibraryTags(context.Background(), LibraryTagsQuery{LibraryID: 3, NodeID: 9, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !page.HasMore || len(page.Entries) != 1 || page.Entries[0].ID != 10 || page.Entries[0].LibraryID == nil || *page.Entries[0].LibraryID != 3 || !page.Entries[0].Legacy || !page.Entries[0].Deleted {
		t.Fatalf("%+v", page)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
