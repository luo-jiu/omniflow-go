package main

import (
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"omniflow-go/internal/repository/postgres/query"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/postgres"
	"gorm.io/gen/field"
	"gorm.io/gorm"
)

// 只核对仓库中的三方契约，不连接 PostgreSQL，也不替代迁移后的实际生成。
func TestGeneratedTables(t *testing.T) {
	expected := defaultTableList()
	for _, dir := range []string{"model", "query"} {
		files, err := filepath.Glob(filepath.Join("..", dir, "*.gen.go"))
		if err != nil {
			t.Fatal(err)
		}
		for i, file := range files {
			files[i] = strings.TrimSuffix(filepath.Base(file), ".gen.go")
		}
		slices.Sort(files)
		if !slices.Equal(files, expected) {
			t.Errorf("%s files %v differ from generator defaults %v", dir, files, expected)
		}
	}

	conn, _, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}

	// WithContext 中的 DAO 保留了 GORM 实际解析的模型。对照 Query 每个导出字段，避免手写第二份列清单。
	q := query.Use(db)
	tables := reflect.ValueOf(q).Elem()
	daos := reflect.ValueOf(q.WithContext(t.Context())).Elem()
	missing := maps.Clone(defaultTableModels)
	for i := range daos.NumField() {
		name := daos.Type().Field(i).Name
		dao, ok := daos.Field(i).Interface().(interface{ UnderlyingDB() *gorm.DB })
		if !ok {
			t.Fatalf("query.%s: cannot inspect generated DAO", name)
		}
		schema := dao.UnderlyingDB().Statement.Schema
		if schema == nil {
			t.Fatalf("query.%s has no model", name)
		}
		if missing[schema.Table] != name || schema.Name != name {
			t.Errorf("query.%s binds %s (%s), expected %s", name, schema.Table, schema.Name, defaultTableModels[schema.Table])
		}
		delete(missing, schema.Table)
		table := tables.FieldByName(name)
		if !table.IsValid() {
			t.Errorf("missing query.%s", name)
			continue
		}
		columns := make(map[string]string)
		for j := range table.NumField() {
			f := table.Type().Field(j)
			if f.IsExported() && f.Name != "ALL" {
				column, ok := table.Field(j).Interface().(field.IColumnName)
				if !ok {
					t.Fatalf("query.%s.%s: cannot inspect generated column", name, f.Name)
				}
				columns[f.Name] = column.ColumnName().String()
			}
		}
		for _, col := range schema.DBNames {
			f := schema.FieldsByDBName[col]
			if columns[f.Name] != col {
				t.Errorf("%s.%s: query column %q, model column %q", name, f.Name, columns[f.Name], col)
			}
			delete(columns, f.Name)
		}
		if len(columns) != 0 {
			t.Errorf("query.%s has columns missing from model: %v", name, columns)
		}
	}
	if len(missing) != 0 {
		t.Errorf("tables missing from query registry: %v", missing)
	}
}
