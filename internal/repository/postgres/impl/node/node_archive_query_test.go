package repository

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// sqlmock 只提供行数据。用 GORM 记录实际绑定的类型、范围和分页，分别核对计数与列表。
type archiveQueryLog struct {
	logger.Interface
	queries []string
}

func (log *archiveQueryLog) Trace(_ context.Context, _ time.Time, sql func() (string, int64), _ error) {
	query, _ := sql()
	query = strings.ReplaceAll(query, `"`, "")
	log.queries = append(log.queries, strings.Join(strings.Fields(query), " "))
}

func TestListArchiveUnitsByBuiltInType(t *testing.T) {
	for _, tc := range []struct {
		kind        string
		directExt   string // 为空时只列目录
		collections bool
	}{
		{"VIDEO", "mp4", true},
		{"AUDIO", "mp3", false},
		{"ASMR", "", false},
		{"COMIC", "", true},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			pool, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			log := &archiveQueryLog{Interface: logger.Discard}
			db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{
				DisableAutomaticPing: true, Logger: log,
			})
			if err != nil {
				t.Fatal(err)
			}

			var rows *sqlmock.Rows
			var want []ArchiveUnitRow
			if tc.directExt != "" {
				rows = sqlmock.NewRows([]string{"id", "card_kind", "media_node_id"}).
					AddRow(51, "media", 51).AddRow(52, "media", 91)
				want = []ArchiveUnitRow{
					{ID: 51, CardKind: "media", MediaNodeID: 51},
					{ID: 52, CardKind: "media", MediaNodeID: 91},
				}
				if tc.collections {
					rows.AddRow(53, "collection", 0)
				}
			} else {
				rows = sqlmock.NewRows([]string{"id", "archive_mode"}).AddRow(52, false)
				want = []ArchiveUnitRow{{ID: 52, CardKind: "media"}}
				if tc.collections {
					rows.AddRow(53, true)
				}
			}
			if tc.collections {
				want = append(want, ArchiveUnitRow{ID: 53, CardKind: "collection"})
			}
			wantTotal := 5 + len(want)
			mock.ExpectQuery(`(?i)select count\(\*\)`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(wantTotal))
			mock.ExpectQuery(`(?i)order by`).WillReturnRows(rows)
			units, total, err := NewNodeRepository(db).ListArchiveUnitsByBuiltInType(
				t.Context(), 81, 27, " "+strings.ToLower(tc.kind)+" ", 5, 3,
			)
			if err != nil {
				t.Fatal(err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
			if total != wantTotal || !slices.Equal(units, want) {
				t.Fatalf("total=%d units=%+v, want %d and %+v", total, units, wantTotal, want)
			}
			if len(log.queries) != 2 {
				t.Fatalf("expected count and page queries, got %d", len(log.queries))
			}
			if tc.directExt == "" {
				for _, sql := range log.queries {
					requireArchiveSQL(t, sql, "library_id = 27", "parent_id = 81", "node_type = 0",
						"built_in_type = '"+tc.kind+"'", "deleted_at IS NULL")
					if !tc.collections {
						requireArchiveSQL(t, sql, "archive_mode = false")
					} else if _, where, _ := strings.Cut(sql, "WHERE"); strings.Contains(where, "archive_mode") {
						t.Errorf("COMIC must include both ordinary directories and collections: %s", where)
					}
				}
				requireArchiveSQL(t, log.queries[1], "ORDER BY nodes.sort_order ASC", "nodes.id ASC", "LIMIT 3 OFFSET 5")
				return
			}
			checkArchiveMediaQueries(t, log.queries, tc.kind, tc.directExt, tc.collections)
		})
	}
}

func checkArchiveMediaQueries(t *testing.T, queries []string, kind, ext string, collections bool) {
	t.Helper()
	mime := "like '" + strings.ToLower(kind) + "/%'"
	for _, sql := range queries {
		candidates, _, _ := strings.Cut(sql, "paged_units as")
		file := archiveSQLPart(candidates, "union all", "'direct_file'")
		dir := archiveSQLPart(candidates, "union all", "'media_directory'")
		collection := archiveSQLPart(candidates, "union all", "'collection'")
		requireArchiveSQL(t, file, "n.deleted_at is null", "n.library_id = 27", "n.parent_id = 81",
			"'media'", "n.node_type = 1", "n.name not like '.%'", mime, "'"+ext+"'")
		if strings.Contains(file, "n.built_in_type") {
			t.Error("direct files must not require a directory's built-in type")
		}
		requireArchiveSQL(t, dir, "'media'", "d.archive_mode = false", "exists", "c.parent_id = d.id",
			"c.library_id = d.library_id", "c.deleted_at is null", "c.node_type = 1", mime, "'"+ext+"'")
		for _, branch := range []string{dir, collection} {
			if branch != "" {
				requireArchiveSQL(t, branch, "d.deleted_at is null", "d.library_id = 27", "d.parent_id = 81",
					"d.node_type = 0", "d.built_in_type = '"+kind+"'")
			}
		}
		if collections {
			requireArchiveSQL(t, collection, "d.archive_mode = true")
		} else if collection != "" || strings.Contains(candidates, "archive_mode = true") {
			t.Error("audio archives must exclude child collections")
		}
	}
	page := queries[1]
	requireArchiveSQL(t, page, "order by sort_order asc, id asc offset 5 limit 3",
		"when pu.unit_kind = 'direct_file' then pu.id", "coalesce(media.id, 0)")
	// 封面也取排序第一项，必须单独检查主媒体的排序。
	media := archiveSQLPart(page, "left join lateral", ") media on pu.unit_kind = 'media_directory'")
	requireArchiveSQL(t, media, "c.parent_id = pu.id", "c.library_id = pu.library_id", "c.deleted_at is null",
		"c.node_type = 1", "c.name not like '.%'", mime, "'"+ext+"'",
		"order by c.sort_order asc, c.id asc limit 1")
}

func archiveSQLPart(sql, separator, marker string) string {
	for _, part := range strings.Split(sql, separator) {
		if strings.Contains(part, marker) {
			return part
		}
	}
	return ""
}

func requireArchiveSQL(t *testing.T, sql string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(sql, part) {
			t.Fatalf("missing %q in %s", part, sql)
		}
	}
}
