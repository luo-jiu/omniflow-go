package repository

import (
	"encoding/json"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	domainnode "omniflow-go/internal/domain/node"
	pgmodel "omniflow-go/internal/repository/postgres/model"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMetadataQueryUsesBoundedScopedSQL(t *testing.T) {
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: "host=localhost user=fixture dbname=fixture sslmode=disable"}), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	sql := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return metadataQuery(tx, domainnode.MetadataQuery{LibraryID: 3, Mode: "children", ParentID: 10, Keyword: "100%_", NodeType: domainnode.TypeDirectory}, 10, 20, 21).Find(&[]pgmodel.Node{})
	})
	for _, part := range []string{"library_id = 3", "id > 20", "parent_id = 10", "node_type = 0", "deleted_at", "ORDER BY id ASC", "LIMIT 21", "100\\%\\_"} {
		if !strings.Contains(sql, part) {
			t.Fatalf("SQL missing %q: %s", part, sql)
		}
	}
	if strings.Count(sqlMetadataSubtreeIDs, "?") != 3 || strings.Count(sqlMetadataPaths, "?") != 5 {
		t.Fatal("recursive query parameter shape changed")
	}
}

func TestMetadataProjectionOmitsStorageSecretsAndBuildsFilePath(t *testing.T) {
	node := domainnode.Node{ID: 8, LibraryID: 3, ParentID: 10, Name: "video", Ext: "mp4", Type: domainnode.TypeFile, StorageKey: "private-key", StorageEndpoint: "private-endpoint", StorageProvider: "mac"}
	entry := metadataEntry(node, "/Videos/video")
	data, _ := json.Marshal(entry)
	if entry.Path != "/Videos/video.mp4" || strings.Contains(string(data), "private") {
		t.Fatalf("unsafe or invalid metadata: %s", data)
	}
}

func TestMetadataTagIntersectionScopesEveryRelationAndPushesCursor(t *testing.T) {
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: "host=localhost user=fixture dbname=fixture sslmode=disable"}), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"ANY", "ALL"} {
		sql := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
			return metadataQuery(tx, domainnode.MetadataQuery{LibraryID: 3, Mode: "search", TagIDs: []uint64{5, 9}, TagMatchMode: mode}, 10, 900, 51).Find(&[]pgmodel.Node{})
		})
		if strings.Contains(sql, "GROUP BY") || strings.Contains(sql, "COUNT(") {
			t.Fatal(sql)
		}
		want := 1
		if mode == "ALL" {
			want = 2
		}
		if strings.Count(sql, "node_id > 900") != want || strings.Count(sql, "library_id = 3") != want+1 {
			t.Fatalf("unscoped relation or cursor: %s", sql)
		}
		if mode == "ALL" && (!strings.Contains(sql, "tag_id = 5") || !strings.Contains(sql, "tag_id = 9")) {
			t.Fatal(sql)
		}
	}
}

func TestMetadataProjectionIncludesResourceConfigurationAndPreciseVersion(t *testing.T) {
	stamp := time.Date(2026, 10, 1, 1, 2, 3, 123456000, time.UTC)
	for _, mode := range []int{0, 1} {
		entry := metadataEntry(domainnode.Node{ID: 9, Type: domainnode.TypeDirectory, BuiltInType: "ASMR", ArchiveMode: mode, UpdatedAt: stamp}, "/ASMR")
		body, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(body, &fields); err != nil {
			t.Fatal(err)
		}
		if fields["builtInType"] != "ASMR" || fields["archiveMode"] != float64(mode) || fields["updatedAt"] != "2026-10-01T01:02:03.123456Z" {
			t.Fatalf("configuration/version projection lost precision or zero: %s", body)
		}
	}
}

func TestMetadataCoverSelectionKeepsUnitOrderAndSkipsInvalidReferences(t *testing.T) {
	sources := []metadataCoverSource{
		{RootID: 10, UnitID: 10, ImageID: 77},
		{RootID: 10, UnitID: 11, ImageID: 81},
		{RootID: 10, UnitID: 12, ImageID: 82},
		{RootID: 10, UnitID: 13, ImageID: 83},
		{RootID: 10, UnitID: 14, ImageID: 84},
		{RootID: 20, UnitID: 20, ImageID: 91},
		{RootID: 20, UnitID: 20, ImageID: 92},
	}
	pinned := map[uint64]uint64{10: 70, 11: 70, 12: 888, 13: 73, 20: 999}
	got := selectMetadataCovers(sources, pinned, map[uint64]bool{70: true, 73: true})
	if !slices.Equal(got[10], []uint64{70, 82, 73}) || !slices.Equal(got[20], []uint64{91, 92}) {
		t.Fatalf("unexpected covers: %v", got)
	}
}
