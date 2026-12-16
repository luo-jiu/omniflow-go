package repository

import (
	"errors"
	"slices"
	"testing"
	"time"

	domainnode "omniflow-go/internal/domain/node"
	pgmodel "omniflow-go/internal/repository/postgres/model"
)

func TestPlanChildSort(t *testing.T) {
	first := time.Unix(10, 123)
	second := first.Add(time.Microsecond)
	jpg := "jpg"
	rows := []*pgmodel.Node{
		{ID: 1, Name: "图10", NodeType: nodeTypeFile, Ext: &jpg, SortOrder: 10, CreatedAt: second, UpdatedAt: first},
		{ID: 5, Name: "图2", NodeType: nodeTypeFile, Ext: &jpg, SortOrder: 20, CreatedAt: first, UpdatedAt: second},
		{ID: 3, Name: "图2", NodeType: nodeTypeDirectory, SortOrder: 30, CreatedAt: first, UpdatedAt: second},
	}
	for _, test := range []struct {
		by   string
		desc bool
		want []childOrderChange
	}{
		{"name", false, []childOrderChange{{3, 10}, {1, 30}}},
		{"name", true, nil},
		{"createdAt", false, []childOrderChange{{5, 10}, {3, 20}, {1, 30}}},
		{"createdAt", true, nil},
		{"updatedAt", false, nil},
		{"updatedAt", true, []childOrderChange{{5, 10}, {3, 20}, {1, 30}}},
	} {
		changes, count, changed, err := planChildSort(rows, SortChildrenInput{By: test.by, Descending: test.desc})
		if err != nil || count != len(rows) || changed != len(test.want) || !slices.Equal(changes, test.want) {
			t.Fatalf("%s descending=%v got %+v counts %d %d error %v", test.by, test.desc, changes, count, changed, err)
		}
	}
	for _, ids := range [][]uint64{{1, 3}, {5, 1}, {3, 9}, {4, 5}, {1, 5, 3, 7}} {
		if _, _, _, err := planChildSort(rows, SortChildrenInput{By: "name", NodeIDs: ids}); !errors.Is(err, ErrConflict) {
			t.Fatalf("accepted stale range %v, got %v", ids, err)
		}
	}
	for _, n := range []int{0, 1} {
		if changes, count, changed, err := planChildSort(rows[:n], SortChildrenInput{By: "name"}); err != nil || count != n || changed != 0 || len(changes) != 0 {
			t.Fatalf("small directory %d unexpectedly changed", n)
		}
	}
}

func TestPlanChildSortDuplicateSlots(t *testing.T) {
	for _, slots := range [][]int32{{1, 3, 3, 8}, {0, 0, 0, 0}, {1, 1, 2, 2}, {2147483645, 2147483646, 2147483646, 2147483647}} {
		rows := []*pgmodel.Node{
			{ID: 1, Name: "last", SortOrder: slots[0]},
			{ID: 2, Name: "x10", SortOrder: slots[1]},
			{ID: 3, Name: "X1", SortOrder: slots[2]},
			{ID: 4, Name: "first", SortOrder: slots[3]},
		}
		changes, count, changed, err := planChildSort(rows, SortChildrenInput{By: "name", NodeIDs: []uint64{2, 3}})
		if err != nil || count != 2 || changed != 2 {
			t.Fatalf("counts %d %d error %v", count, changed, err)
		}
		for _, item := range changes {
			rows[item.ID-1].SortOrder = item.Order
		}
		if !(rows[0].SortOrder <= rows[2].SortOrder && rows[2].SortOrder < rows[1].SortOrder && rows[1].SortOrder <= rows[3].SortOrder) {
			t.Fatalf("invalid ordering for %v, updates %+v", slots, changes)
		}
		if slots[3] == 8 && (rows[0].SortOrder != 1 || rows[3].SortOrder != 8) {
			t.Fatalf("updated neighbors unnecessarily %+v", changes)
		}
	}
}

func TestSortChildrenWithPostgres(t *testing.T) {
	tx := rootTestDatabase(t)
	if err := tx.Exec(`INSERT INTO nodes(id,library_id,parent_id,node_type,name,sort_order,deleted_at) VALUES
		(90,7,0,0,'root',0,NULL), (91,7,90,0,'z',10,NULL), (93,7,90,0,'图10',20,NULL),
		(92,7,90,1,'图2',30,NULL), (94,7,90,1,'a',40,NULL), (95,7,90,1,'deleted',25,now()),
		(96,7,93,1,'nested',5,NULL), (97,8,90,1,'foreign',25,NULL)`).Error; err != nil {
		t.Fatal(err)
	}
	repo := NewNodeRepository(tx)
	input := SortChildrenInput{ParentID: 90, LibraryID: 7, By: "name", NodeIDs: []uint64{93, 92}}
	count, changed, err := repo.SortDirectChildren(t.Context(), input)
	if err != nil || count != 2 || changed != 2 {
		t.Fatalf("sort %d %d %v", count, changed, err)
	}
	if _, _, err := repo.SortDirectChildren(t.Context(), input); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale selection got %v", err)
	}
	var slots []int32
	if err := tx.Raw("SELECT sort_order FROM nodes ORDER BY id").Scan(&slots).Error; err != nil || !slices.Equal(slots, []int32{0, 10, 20, 30, 40, 25, 5, 25}) {
		t.Fatalf("unexpected slots %v, error %v", slots, err)
	}
	input.NodeIDs = nil
	count, changed, err = repo.SortDirectChildren(t.Context(), input)
	if err != nil || count != 4 || changed != 4 {
		t.Fatalf("whole directory %d %d %v", count, changed, err)
	}
	var ids []int64
	if err := tx.Raw("SELECT id FROM nodes WHERE parent_id = 90 AND library_id = 7 AND deleted_at IS NULL AND updated_at = '2000-01-01' AND created_at = now() ORDER BY sort_order,id").Scan(&ids).Error; err != nil || !slices.Equal(ids, []int64{94, 91, 92, 93}) {
		t.Fatalf("unexpected order or timestamps %v, error %v", ids, err)
	}
	if _, changed, err := repo.SortDirectChildren(t.Context(), input); err != nil || changed != 0 {
		t.Fatalf("repeated sort changed %d items, error %v", changed, err)
	}

	// 使用和上传完成相同的节点创建路径，名字排在最前的新文件仍应追加到末尾。
	if err := tx.Exec("CREATE TEMP TABLE node_files(file_id bigint, library_id bigint) ON COMMIT DROP").Error; err != nil {
		t.Fatal(err)
	}
	file, err := repo.CreateNode(t.Context(), CreateNodeInput{
		Name: "000", Ext: "png", Type: domainnode.TypeFile, LibraryID: 7, ParentID: 90,
	})
	if err != nil {
		t.Fatal(err)
	}
	children, err := repo.ListDirectChildren(t.Context(), 90, 7)
	if err != nil || len(children) != 5 || children[4].ID != file.ID {
		t.Fatalf("new file not appended, children %v, error %v", children, err)
	}
}
