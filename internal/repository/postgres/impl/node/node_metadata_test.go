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

func TestMetadataDirectParentWithPostgres(t *testing.T) {
	tx := rootTestDatabase(t)
	for _, sql := range []string{
		`CREATE TEMP TABLE node_files(file_id bigint PRIMARY KEY, library_id bigint) ON COMMIT DROP`,
		`CREATE TEMP TABLE node_tag_rel(library_id bigint, node_id bigint, tag_id bigint) ON COMMIT DROP`,
		`INSERT INTO nodes(id, library_id, parent_id, node_type, name, built_in_type, archive_mode) VALUES
		  (10,7,NULL,0,'root','DEF',false), (11,7,10,0,'archive','VIDEO',true),
		  (12,7,11,0,'collection','VIDEO',true), (13,7,12,0,'unit','VIDEO',false),
		  (14,7,13,1,'episode','DEF',false), (15,7,18,1,'foreign-parent','DEF',false),
		  (16,7,17,1,'broken-chain','DEF',false), (17,7,100,0,'orphan','AUDIO',true),
		  (18,8,10,0,'foreign','VIDEO',true)`,
		`INSERT INTO node_tag_rel(library_id,node_id,tag_id) VALUES (7,12,5), (7,14,5), (7,15,5), (7,16,5)`,
	} {
		if err := tx.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	repo := NewNodeRepository(tx)
	query := domainnode.MetadataQuery{LibraryID: 7, Mode: "search", TagIDs: []uint64{5}}
	rows, err := repo.QueryMetadata(t.Context(), query, 10, 0, 20)
	if err != nil || len(rows) != 4 {
		t.Fatalf("tagged nodes: %+v, %v", rows, err)
	}
	for i, mode := range []int{1, 0} {
		if rows[i].ParentBuiltInType != "VIDEO" || rows[i].ParentArchiveMode == nil || *rows[i].ParentArchiveMode != mode {
			t.Fatalf("expected VIDEO parent with archive mode %d for %+v", mode, rows[i])
		}
	}
	for _, row := range rows[2:] {
		if row.Path != "" || row.ParentBuiltInType != "" || row.ParentArchiveMode != nil {
			t.Fatalf("unrooted parent metadata: %+v", row)
		}
	}
	if err := tx.Exec("UPDATE nodes SET parent_id = 10 WHERE id = 14").Error; err != nil {
		t.Fatal(err)
	}
	rows, err = repo.QueryMetadata(t.Context(), domainnode.MetadataQuery{LibraryID: 7, Mode: "node", NodeID: 14}, 10, 0, 1)
	if err != nil || len(rows) != 1 || rows[0].ParentBuiltInType != "DEF" || rows[0].ParentArchiveMode == nil || *rows[0].ParentArchiveMode != 0 {
		t.Fatalf("moved recent node: %+v, %v", rows, err)
	}
}

func TestMetadataVideoArtworkWithPostgres(t *testing.T) {
	tx := rootTestDatabase(t)
	for _, statement := range []string{
		`CREATE TEMP TABLE node_files (file_id bigint PRIMARY KEY, library_id bigint, mime_type text, file_size bigint) ON COMMIT DROP`,
		`INSERT INTO nodes(id, library_id, node_type, name, built_in_type, archive_mode) VALUES
		  (10,7,0,'unit','VIDEO',false), (20,7,0,'collection','VIDEO',true),
		  (30,7,0,'empty','VIDEO',false), (40,7,0,'illustrated','VIDEO',false)`,
		`INSERT INTO nodes(id, parent_id, library_id, node_type, name, ext, sort_order) VALUES
		  (11,10,7,1,'second','mp4',3), (12,10,7,1,'first','bin',2), (13,10,7,1,'.hidden','mp4',0),
		  (14,10,8,1,'foreign','mp4',0), (15,10,7,1,'deleted','mp4',0), (16,10,7,1,'unbound','mp4',0),
		  (21,20,7,1,'direct','mp4',3), (24,23,7,1,'nested','mp4',0), (26,25,7,1,'nested collection video','mp4',0),
		  (41,40,7,1,'poster','jpg',0), (42,40,7,1,'video','mp4',1), (43,40,8,1,'foreign poster','jpg',0),
		  (44,40,7,1,'.poster','jpg',-1)`,
		`UPDATE nodes SET deleted_at=now() WHERE id=15`,
		`INSERT INTO nodes(id, parent_id, library_id, node_type, name, built_in_type, archive_mode, sort_order) VALUES
		  (22,20,7,0,'empty unit','VIDEO',false,1), (23,20,7,0,'unit','VIDEO',false,2),
		  (25,20,7,0,'.nested collection','VIDEO',true,0), (31,30,7,0,'ordinary folder','VIDEO',false,0)`,
		`INSERT INTO node_files SELECT id, library_id,
		  CASE WHEN ext='jpg' THEN 'image/jpeg' WHEN id=12 THEN 'video/mp4' ELSE 'application/octet-stream' END,
		  123 FROM nodes WHERE node_type=1 AND id <> 16`,
		`UPDATE nodes SET updated_at='2026-12-01T10:00:00.123456+08:00' WHERE id=12`,
	} {
		if err := tx.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	nodes := map[uint64]domainnode.Node{
		11: {ViewMeta: `{"coverNodeId":44}`},
		12: {ViewMeta: `{"coverNodeId":43}`},
	}
	entries := []domainnode.MetadataEntry{
		{ID: 10, Type: domainnode.TypeDirectory, BuiltInType: "VIDEO", Path: "/unit"},
		{ID: 20, Type: domainnode.TypeDirectory, BuiltInType: "VIDEO", ArchiveMode: 1, Path: "/collection"},
		{ID: 30, Type: domainnode.TypeDirectory, BuiltInType: "VIDEO", Path: "/empty"},
		{ID: 40, Type: domainnode.TypeDirectory, BuiltInType: "VIDEO", Path: "/illustrated"},
		{ID: 11, Type: domainnode.TypeFile, Ext: "mp4", Path: "/unit/second.mp4"},
		{ID: 12, Type: domainnode.TypeFile, MIMEType: "video/mp4", Path: "/unit/first.bin"},
	}
	repo := NewNodeRepository(tx)
	if err := repo.attachMetadataCovers(t.Context(), 7, entries, nodes); err != nil {
		t.Fatal(err)
	}
	for index, id := range []uint64{12, 26, 0, 42, 0, 0} {
		if entries[index].PreviewVideoNodeID != id {
			t.Fatalf("entry %d preview = %d, want %d", entries[index].ID, entries[index].PreviewVideoNodeID, id)
		}
	}
	if entries[0].PreviewVideoUpdatedAt != "2026-12-01T02:00:00.123456Z" || entries[2].PreviewVideoUpdatedAt != "" {
		t.Fatalf("unexpected video versions: %+v", entries)
	}
	for i, ids := range [][]uint64{nil, nil, nil, {41}, {44}, nil} {
		if !slices.Equal(entries[i].CoverNodeIDs, ids) {
			t.Fatalf("entry %d covers = %v, want %v", entries[i].ID, entries[i].CoverNodeIDs, ids)
		}
	}
	if err := tx.Exec("UPDATE nodes SET sort_order=0 WHERE id=21").Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.attachMetadataCovers(t.Context(), 7, entries[1:2], nodes); err != nil || entries[1].PreviewVideoNodeID != 21 {
		t.Fatalf("collection should now start with direct file: %+v, %v", entries[1], err)
	}
	// 首项是子合集，内含普通单元与视频。后续卡片也有封面，不能进入最近列表的候选。
	for _, statement := range []string{
		`UPDATE nodes SET sort_order=3, view_meta='{"coverNodeId":49}' WHERE id=21`,
		`INSERT INTO nodes(id,parent_id,library_id,node_type,name,built_in_type,archive_mode,sort_order) VALUES
		  (27,25,7,0,'.playable unit','VIDEO',false,1), (28,25,7,0,'deeper collection','VIDEO',true,0)`,
		`UPDATE nodes SET parent_id=27, view_meta='{"coverNodeId":48}' WHERE id=26`,
		`INSERT INTO nodes(id,parent_id,library_id,node_type,name,ext) VALUES
		  (45,20,7,1,'archive poster','jpg'), (46,25,7,1,'collection poster','jpg'),
		  (47,27,7,1,'unit poster','jpg'), (48,40,7,1,'video cover','jpg'), (49,40,7,1,'later cover','jpg')`,
		`INSERT INTO node_files SELECT id, library_id,'image/jpeg',100 FROM nodes WHERE id BETWEEN 45 AND 49`,
		`UPDATE nodes SET view_meta='{"coverNodeId":44}' WHERE id=20`,
		`UPDATE nodes SET view_meta='{"coverNodeId":41}' WHERE id=25`,
		`UPDATE nodes SET view_meta='{"coverNodeId":46}' WHERE id=27`,
	} {
		if err := tx.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	expectCollection := func(frame uint64, covers ...uint64) {
		t.Helper()
		if err := repo.attachMetadataCovers(t.Context(), 7, entries[1:2], nodes); err != nil {
			t.Fatal(err)
		}
		entry := entries[1]
		if entry.PreviewVideoNodeID != frame || !slices.Equal(entry.PreviewCoverNodeIDs, covers) {
			t.Fatalf("collection preview = %v / frame %d, want %v / frame %d", entry.PreviewCoverNodeIDs, entry.PreviewVideoNodeID, covers, frame)
		}
	}
	expectCollection(26, 44, 45, 41, 46, 47, 48)
	child := []domainnode.MetadataEntry{{ID: 25, Type: domainnode.TypeDirectory, BuiltInType: "VIDEO", ArchiveMode: 1, Path: "/collection/child"}}
	if err := repo.attachMetadataCovers(t.Context(), 7, child, nodes); err != nil || child[0].PreviewVideoNodeID != 26 ||
		!slices.Equal(child[0].PreviewCoverNodeIDs, []uint64{41, 46, 47, 48}) {
		t.Fatalf("child collection must resolve the same video independently: %+v, %v", child[0], err)
	}
	if err := tx.Exec("UPDATE nodes SET deleted_at=now() WHERE id=26").Error; err != nil {
		t.Fatal(err)
	}
	expectCollection(0, 44, 45, 41, 46)
	if err := tx.Exec("UPDATE nodes SET deleted_at=now() WHERE id=25").Error; err != nil {
		t.Fatal(err)
	}
	expectCollection(24, 44, 45)
}

func TestMetadataEmptyVideoPreviewDoesNotInheritLaterCovers(t *testing.T) {
	entries := []domainnode.MetadataEntry{
		{ID: 20, Type: domainnode.TypeDirectory, BuiltInType: "VIDEO", Path: "/archive", CoverNodeIDs: []uint64{49}},
		{ID: 21, Type: domainnode.TypeFile},
	}
	applyMetadataVideoArtwork(entries, nil, nil, nil)
	body, err := json.Marshal(entries)
	if err != nil || strings.Count(string(body), `"previewCoverNodeIds":[]`) != 1 || entries[0].PreviewCoverNodeIDs == nil {
		t.Fatalf("expected an explicit empty candidate list only for the video folder: %s, %v", body, err)
	}
}
