package repository

import (
	"strings"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	pgmodel "omniflow-go/internal/repository/postgres/model"
)

func TestLibraryTagQueryIsolationAndLiteralSearch(t *testing.T) {
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: "host=unused", PreferSimpleProtocol: true}), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	var rows []*pgmodel.Tag
	query := libraryTagQuery(db, LibraryTagFilter{LibraryID: 3, Keyword: `a%_\b`}, 20, 51, false).Find(&rows).Statement
	sql := query.SQL.String()
	for _, part := range []string{"library_id", "deleted_at IS NULL", "normalized_name ILIKE", "id >", "LIMIT"} {
		if !strings.Contains(sql, part) {
			t.Fatalf("missing %s: %s", part, sql)
		}
	}
	foundEscaped := false
	for _, value := range query.Vars {
		if text, ok := value.(string); ok && text == `%a\%\_\\b%` {
			foundEscaped = true
		}
	}
	if !foundEscaped {
		t.Fatalf("wildcards not escaped: %#v", query.Vars)
	}
	for _, filter := range []LibraryTagFilter{{LibraryID: 3, IDs: []uint64{8}}, {LibraryID: 3, NodeID: 9}} {
		query = libraryTagQuery(db, filter, 0, 101, false).Find(&rows).Statement
		if strings.Contains(query.SQL.String(), `"tags"."deleted_at" IS NULL`) || strings.Contains(query.SQL.String(), "deleted_at IS NULL") {
			t.Fatalf("selected tags hid deleted definitions: %s", query.SQL.String())
		}
		if !strings.Contains(query.SQL.String(), "library_id") {
			t.Fatal("selected definitions lost library boundary")
		}
	}
	query = libraryTagQuery(db, LibraryTagFilter{LibraryID: 3}, 0, 51, true).Find(&rows).Statement
	if !strings.Contains(query.SQL.String(), "EXISTS") || !strings.Contains(query.SQL.String(), "tag_id = tags.id") {
		t.Fatalf("legacy query lost indexed existence check: %s", query.SQL.String())
	}
}
