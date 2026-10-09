package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	domainnode "omniflow-go/internal/domain/node"
)

func updateNodeRows(nodeType int, updatedAt time.Time) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "library_id", "parent_id", "node_type", "built_in_type", "archive_mode", "view_meta", "updated_at"}).
		AddRow(9, 3, 8, nodeType, "COMIC", false, `{"keep":true}`, updatedAt)
}

func TestUpdateNodeConditionsAndTransaction(t *testing.T) {
	for _, scenario := range []string{"execute", "dry-run", "stale", "stale-dry-run", "wrong-library-or-missing", "file", "write-failed", "commit-unknown", "no-op-stale"} {
		t.Run(scenario, func(t *testing.T) {
			u, mock := newTagDeltaTest(t)
			stamp := time.Date(2026, 10, 1, 1, 2, 3, 123456000, time.UTC)
			expected := stamp.Format(time.RFC3339Nano)
			archiveMode := 1
			cmd := UpdateNodeCommand{Actor: actor.Actor{ID: "7", Kind: actor.KindUser}, LibraryID: 3,
				ExpectedUpdatedAt: &expected, RequireDirectory: true, ArchiveMode: &archiveMode,
				DryRun: scenario == "dry-run" || scenario == "stale-dry-run"}
			if scenario == "no-op-stale" {
				cmd.ArchiveMode = nil
			}
			mock.ExpectBegin()
			rows := updateNodeRows(0, stamp)
			switch scenario {
			case "stale", "stale-dry-run", "no-op-stale":
				rows = updateNodeRows(0, stamp.Add(time.Microsecond))
			case "wrong-library-or-missing":
				rows = sqlmock.NewRows([]string{"id"})
			case "file":
				rows = updateNodeRows(1, stamp)
			}
			mock.ExpectQuery(`SELECT .* FROM "nodes" .*FOR UPDATE`).WithArgs(int64(9), int64(3), 1).WillReturnRows(rows)
			switch scenario {
			case "execute", "dry-run", "write-failed", "commit-unknown":
				write := mock.ExpectExec(`UPDATE "nodes" SET "archive_mode"=.*"updated_at"=`).
					WithArgs(true, sqlmock.AnyArg(), int64(9), int64(3))
				if scenario == "write-failed" {
					write.WillReturnError(errors.New("write unavailable"))
				} else {
					write.WillReturnResult(sqlmock.NewResult(0, 1))
				}
			}
			switch scenario {
			case "execute":
				mock.ExpectCommit()
			case "commit-unknown":
				mock.ExpectCommit().WillReturnError(errors.New("connection lost"))
			default:
				mock.ExpectRollback()
			}
			err := u.Update(context.Background(), 9, cmd)
			switch scenario {
			case "execute", "dry-run":
				if err != nil {
					t.Fatal(err)
				}
			case "stale", "stale-dry-run", "no-op-stale":
				if !errors.Is(err, ErrConflict) {
					t.Fatalf("expected stale conflict, got %v", err)
				}
			case "wrong-library-or-missing":
				if !errors.Is(err, ErrNotFound) {
					t.Fatalf("expected not found, got %v", err)
				}
			case "file":
				if !errors.Is(err, ErrInvalidArgument) {
					t.Fatalf("expected directory constraint, got %v", err)
				}
			default:
				if err == nil {
					t.Fatal("expected failure")
				}
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestUpdateNodeFinalConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, currentType, nextType string
		nodeType                    domainnode.Type
		currentArchive, nextArchive int
		setType, setArchive, valid  bool
	}{
		{name: "create archive", currentType: "DEF", nextType: "COMIC", nodeType: domainnode.TypeDirectory, nextArchive: 1, setType: true, setArchive: true, valid: true},
		{name: "reset closes archive", currentType: "COMIC", nextType: "DEF", nodeType: domainnode.TypeDirectory, currentArchive: 1, setType: true, valid: true},
		{name: "reject explicit DEF archive", currentType: "COMIC", nextType: "DEF", nodeType: domainnode.TypeDirectory, nextArchive: 1, setType: true, setArchive: true},
		{name: "reject archive without type", currentType: "DEF", nodeType: domainnode.TypeDirectory, nextArchive: 1, setArchive: true},
		{name: "reject unknown", currentType: "DEF", nextType: "WHATEVER", nodeType: domainnode.TypeDirectory, setType: true},
		{name: "reject bad archive enum", currentType: "COMIC", nodeType: domainnode.TypeDirectory, nextArchive: 2, setArchive: true},
		{name: "COMIC file legacy", currentType: "DEF", nextType: "COMIC", nodeType: domainnode.TypeFile, setType: true, valid: true},
		{name: "ASMR file legacy", currentType: "DEF", nextType: "ASMR", nodeType: domainnode.TypeFile, setType: true, valid: true},
		{name: "file cannot archive", currentType: "COMIC", nodeType: domainnode.TypeFile, nextArchive: 1, setArchive: true},
		{name: "audio file incompatible", currentType: "DEF", nextType: "AUDIO", nodeType: domainnode.TypeFile, setType: true},
		{name: "leave historical data on view only", currentType: "CUSTOM", nodeType: domainnode.TypeFile, currentArchive: 1, valid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := UpdateNodeCommand{}
			if tc.setType {
				cmd.BuiltInType = &tc.nextType
			}
			if tc.setArchive {
				cmd.ArchiveMode = &tc.nextArchive
			}
			if tc.name == "leave historical data on view only" {
				viewMeta := `{"keep":true,"page":2}`
				cmd.ViewMeta = &viewMeta
			}
			updates, err := prepareNodeUpdateFields(domainnode.Node{Type: tc.nodeType, BuiltInType: tc.currentType, ArchiveMode: tc.currentArchive}, cmd)
			if (err == nil) != tc.valid {
				t.Fatalf("updates=%+v err=%v", updates, err)
			}
			if tc.name == "reset closes archive" && updates["archive_mode"] != false {
				t.Fatalf("archive not closed: %+v", updates)
			}
			if tc.name == "leave historical data on view only" &&
				(len(updates) != 1 || updates["view_meta"] != *cmd.ViewMeta) {
				t.Fatalf("view-only update modified historical resource configuration: %+v", updates)
			}
		})
	}
}

func TestUpdateNodeRejectsBadVersionAndPermission(t *testing.T) {
	u, mock := newTagDeltaTest(t)
	for _, bad := range []string{"", "yesterday", "2026-10-01", "0001-01-01T00:00:00Z"} {
		err := u.Update(context.Background(), 9, UpdateNodeCommand{LibraryID: 3, ExpectedUpdatedAt: &bad})
		if !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("accepted %q: %v", bad, err)
		}
	}
	u.authorizer = tagDeltaDenyAuthorizer{}
	err := u.Update(context.Background(), 9, UpdateNodeCommand{LibraryID: 3, Actor: actor.Actor{ID: "7", Kind: actor.KindUser}})
	if !errors.Is(err, authz.ErrPermissionDenied) {
		t.Fatalf("expected permission denied, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateNodeLegacyRequestKeepsOptionalConditions(t *testing.T) {
	u, mock := newTagDeltaTest(t)
	stamp := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`SELECT .* FROM "nodes"`).WithArgs(int64(9), 1).WillReturnRows(updateNodeRows(0, stamp))
	mock.ExpectQuery(`SELECT .* FROM "nodes"`).WithArgs(int64(3), int64(9)).WillReturnRows(updateNodeRows(0, stamp))
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT .* FROM "nodes" .*FOR UPDATE`).WithArgs(int64(9), int64(3), 1).WillReturnRows(updateNodeRows(0, stamp))
	viewMeta := `{"keep":true,"page":2}`
	mock.ExpectExec(`UPDATE "nodes" SET`).WithArgs(sqlmock.AnyArg(), viewMeta, int64(9), int64(3)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	if err := u.Update(context.Background(), 9, UpdateNodeCommand{ViewMeta: &viewMeta}); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateNodeMetadataCannotReplaceTagRelations(t *testing.T) {
	for _, snapshot := range []string{`{"tag":"old text","tagIds":[2],"large":9007199254740993}`, `{"large":9007199254740993}`} {
		updates, err := prepareNodeUpdateFields(domainnode.Node{ViewMeta: `{"tagIds":[1,99]}`}, UpdateNodeCommand{ViewMeta: &snapshot})
		if err != nil {
			t.Fatal(err)
		}
		var meta map[string]json.RawMessage
		if err := json.Unmarshal([]byte(updates["view_meta"].(string)), &meta); err != nil {
			t.Fatal(err)
		}
		if string(meta["tagIds"]) != `[1,99]` || string(meta["large"]) != `9007199254740993` || meta["tag"] != nil {
			t.Fatalf("stale metadata changed tags or integer precision: %s", updates["view_meta"])
		}
	}
	input := `{"tagIds":[3]}`
	updates, err := prepareNodeUpdateFields(domainnode.Node{ViewMeta: `{}`}, UpdateNodeCommand{ViewMeta: &input})
	if err != nil || updates["view_meta"] != `{}` {
		t.Fatalf("metadata introduced tags outside delta API: %v %v", updates, err)
	}
	legacyInput := `{"sn":"new serial"}`
	updates, err = prepareNodeUpdateFields(domainnode.Node{ViewMeta: `{"tag":"legacy display"}`}, UpdateNodeCommand{ViewMeta: &legacyInput})
	if err != nil || updates["view_meta"] != `{"sn":"new serial","tag":"legacy display"}` {
		t.Fatalf("unrelated metadata save lost legacy display: %v %v", updates, err)
	}
}
